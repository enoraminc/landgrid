package registry

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/enoraminc/landgrid/geo"
)

// ErrJournal means that a journal file cannot be trusted or written.
var ErrJournal = errors.New("journal")

// Op names a kind of change.
type Op string

// The changes that a journal can hold.
const (
	OpRegister  Op = "register"
	OpSubdivide Op = "subdivide"
	OpMerge     Op = "merge"
	OpRequest   Op = "request-transfer"
	OpApprove   Op = "approve-transfer"
	OpReject    Op = "reject-transfer"
)

// Entry is one change. Hash covers every other field, and Prev is the hash of
// the entry before it, so no entry can be altered, removed or moved without
// breaking every hash that follows.
type Entry struct {
	Seq      int           `json:"seq"`
	At       time.Time     `json:"at"`
	By       string        `json:"by"`
	Op       Op            `json:"op"`
	Parcels  []string      `json:"parcels,omitempty"` // parcels it applies to
	Created  []string      `json:"created,omitempty"` // parcels it made
	Transfer string        `json:"transfer,omitempty"`
	Owner    string        `json:"owner,omitempty"`
	Title    string        `json:"title,omitempty"`
	Reason   string        `json:"reason,omitempty"`
	Shapes   []geo.Polygon `json:"shapes,omitempty"`
	Prev     string        `json:"prev"`
	Hash     string        `json:"hash"`
}

// seal sets the hash. It hashes the JSON form, in which every value is quoted
// or delimited, so two different entries never hash the same text.
func (e *Entry) seal() error {
	e.Hash = ""
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	e.Hash = hex.EncodeToString(sum[:])
	return nil
}

// commit checks a request, writes it to the journal and only then changes the
// state. The caller holds the lock.
//
// Before anything is written, the finished line is read back as Open would read
// it. If that does not give exactly the same entry, the request is refused: one
// entry that cannot be read would make the whole file useless. The state changes
// by what was read, so it is always the one that the file gives.
func (r *Registry) commit(e Entry) (Entry, error) {
	if _, err := r.plan(&e); err != nil {
		return e, err
	}
	e.Seq, e.At, e.Prev = len(r.journal)+1, r.now().UTC().Truncate(time.Millisecond), r.head()
	if err := e.seal(); err != nil {
		return e, err
	}
	line, err := json.Marshal(e)
	if err != nil {
		return e, err
	}
	e, change, err := r.read(line)
	if err != nil {
		return e, fmt.Errorf("%w: %v", ErrReplay, err)
	}
	if r.file != nil {
		if err := r.write(line); err != nil {
			return e, fmt.Errorf("%w: %w", ErrJournal, err)
		}
	}
	change()
	r.journal = append(r.journal, e)
	return e, nil
}

// write adds one line to the file and waits for the disk. After a failure it
// cuts the file back. If that fails too, the size no longer matches and every
// later write is refused.
func (r *Registry) write(line []byte) error {
	line = append(line, '\n')
	info, err := r.file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != r.size {
		return errors.New("something else has changed the file; open it again")
	}
	if _, err = r.file.WriteAt(line, r.size); err == nil {
		err = r.file.Sync()
	}
	if err != nil {
		return errors.Join(err, r.file.Truncate(r.size))
	}
	r.size += int64(len(line))
	return nil
}

func (r *Registry) head() string {
	if len(r.journal) == 0 {
		return ""
	}
	return r.journal[len(r.journal)-1].Hash
}

// Open loads a registry from a journal file, or starts one if the file does
// not exist. It replays every entry through the same rules as a live request.
// An altered entry, or one that the rules would have refused, is an error.
//
// The last line may have no line end. If the entry is whole, Open keeps it and
// adds the line end. If it is the start of the next entry, a crash cut it off
// while it was being written. Its request was never confirmed, so Open moves
// it to a new file beside the journal; see CutOff. Anything else is an error,
// and Open does not change the file.
//
// Only one process may use a file at a time.
func Open(path string) (*Registry, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	r := New()
	end, err := r.replay(f)
	switch {
	case err != nil:
	case end.missing:
		if _, err = f.WriteAt([]byte("\n"), r.size); err == nil {
			err = f.Sync()
			r.size++
		}
	case len(end.cutOff) > 0:
		err = r.setAside(f, path, end.cutOff)
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("%w %s: %w", ErrJournal, path, err), f.Close())
	}
	r.file = f
	return r, nil
}

// setAside saves the start of an entry in a file of its own, and only then
// removes it from the journal.
func (r *Registry) setAside(f *os.File, path string, start []byte) error {
	aside, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".cut-off-*")
	if err != nil {
		return err
	}
	_, err = aside.Write(start)
	if err = errors.Join(err, aside.Sync(), aside.Close()); err != nil {
		return err
	}
	r.cutOff = aside.Name()
	return errors.Join(f.Truncate(r.size), f.Sync())
}

// CutOff returns the name of the file that holds what Open removed from the
// end of the journal, or "" if it removed nothing.
func (r *Registry) CutOff() string { return r.cutOff }

// Read loads a registry from a journal without changing it, and keeps the
// result in memory only. Unlike Open, it reports a last line that was cut off.
func Read(journal io.Reader) (*Registry, error) {
	r := New()
	end, err := r.replay(journal)
	if err == nil && len(end.cutOff) > 0 {
		err = errors.New("the last line was cut off")
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrJournal, err)
	}
	return r, nil
}

// ending is what replay found after the last line end.
type ending struct {
	missing bool   // a whole entry that lacks only its line end
	cutOff  []byte // the start of an entry
}

// replay applies every whole entry.
func (r *Registry) replay(file io.Reader) (end ending, err error) {
	in := bufio.NewReader(file)
	for {
		line, err := in.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return end, err
		}
		if len(line) == 0 {
			return end, nil
		}
		if err == io.EOF {
			// An entry that was cut off is never valid JSON.
			if end.missing = json.Valid(line); !end.missing {
				start := fmt.Appendf(nil, `{"seq":%d,`, len(r.journal)+1)
				if n := min(len(start), len(line)); !bytes.Equal(line[:n], start[:n]) {
					return end, errors.New("the last line is not a journal entry; is this the right file?")
				}
				end.cutOff = line
				return end, nil
			}
		}
		if err := r.replayLine(bytes.TrimSuffix(line, []byte("\n"))); err != nil {
			return end, fmt.Errorf("entry %d: %w", len(r.journal)+1, err)
		}
		r.size += int64(len(line))
	}
}

func (r *Registry) replayLine(line []byte) error {
	e, change, err := r.read(line)
	if err != nil {
		return err
	}
	change()
	r.journal = append(r.journal, e)
	return nil
}

// read checks a line of the journal against the current state. It returns the
// entry and the change to make, and changes nothing itself. A new entry goes
// through it before it is written, and every entry when a file is opened.
func (r *Registry) read(line []byte) (e Entry, change func(), err error) {
	if bytes.HasSuffix(line, []byte("\r")) {
		return e, nil, errors.New("the line ends in CR LF, as some Windows programs write it; a journal has only LF")
	}
	if err := json.Unmarshal(line, &e); err != nil {
		return e, nil, err
	}
	want := e.Hash
	e.Seq, e.Prev = len(r.journal)+1, r.head()
	if change, err = r.plan(&e); err != nil {
		return e, nil, err
	}
	if err := e.seal(); err != nil {
		return e, nil, err
	}
	// Comparing the whole line also catches fields that decoding ignores.
	again, err := json.Marshal(e)
	if err != nil {
		return e, nil, err
	}
	if e.Hash != want || !bytes.Equal(again, line) {
		return e, nil, errors.New("the entry has been altered")
	}
	return e, change, nil
}

// Close closes the journal file, if there is one.
func (r *Registry) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file == nil {
		return nil
	}
	return r.file.Close()
}

// Head returns the hash of the last entry. The chain alone cannot show that
// entries were cut from the end, or that the whole file was written again.
// Keep a copy of the head somewhere else and compare it with Journal later.
func (r *Registry) Head() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.head()
}

// Journal returns every entry, oldest first.
func (r *Registry) Journal() []Entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Entry, len(r.journal))
	for i, e := range r.journal {
		out[i] = e.copy()
	}
	return out
}

// History returns the entries that concern a parcel or any parcel that it was
// made from, oldest first.
func (r *Registry) History(id string) ([]Entry, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if _, ok := r.parcels[id]; !ok {
		return nil, fmt.Errorf("parcel %q: %w", id, ErrNotFound)
	}
	family := map[string]bool{}
	for todo := []string{id}; len(todo) > 0; {
		next := todo[0]
		todo = todo[1:]
		if !family[next] {
			family[next] = true
			todo = append(todo, r.parcels[next].Parents...)
		}
	}
	out := []Entry{}
	for _, e := range r.journal {
		ids := append(slices.Clone(e.Parcels), e.Created...)
		if t := r.transfers[e.Transfer]; t != nil {
			ids = append(ids, t.Parcel)
		}
		if slices.ContainsFunc(ids, func(id string) bool { return family[id] }) {
			out = append(out, e.copy())
		}
	}
	return out, nil
}

func (e Entry) copy() Entry {
	e.Parcels, e.Created, e.Shapes = slices.Clone(e.Parcels), slices.Clone(e.Created), slices.Clone(e.Shapes)
	return e
}
