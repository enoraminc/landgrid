package registry

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/enoraminc/landgrid/geo"
)

// plot is a rectangle on a grid of 0.0001 degrees, about 11 m.
func plot(t testing.TB, x, y, w, h int) geo.Polygon {
	t.Helper()
	at := func(x, y int) [2]float64 { return [2]float64{-30 + float64(x)*1e-4, 45 + float64(y)*1e-4} }
	p, err := geo.New([][][2]float64{{at(x, y), at(x+w, y), at(x+w, y+h), at(x, y+h), at(x, y)}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestLifeOfAParcel(t *testing.T) {
	r := New()
	a := must(r.Register("ann", "Oak Farm", "D-1", plot(t, 0, 0, 10, 10)))
	b := must(r.Register("ann", "Oak Farm", "D-2", plot(t, 10, 0, 10, 10)))
	if _, err := r.Register("bob", "Elm Farm", "D-3", plot(t, 5, 5, 10, 10)); !errors.Is(err, ErrOverlap) {
		t.Fatalf("overlap: got %v", err)
	}
	if _, err := r.Subdivide("ann", b.ID, []geo.Polygon{plot(t, 10, 0, 4, 10), plot(t, 15, 0, 5, 10)}); !errors.Is(err, geo.ErrGap) {
		t.Fatalf("gap: got %v", err)
	}
	parts := must(r.Subdivide("ann", b.ID, []geo.Polygon{plot(t, 10, 0, 5, 10), plot(t, 15, 0, 5, 10)}))
	if d := parts[0].AreaSqM + parts[1].AreaSqM - b.AreaSqM; d > 1e-3 || d < -1e-3 {
		t.Errorf("the parts differ from the parcel by %v m²", d)
	}
	if got := must(r.Neighbours(parts[0].ID)); !reflect.DeepEqual(got, []string{a.ID, parts[1].ID}) {
		t.Errorf("neighbours = %v", got)
	}
	// The divided parcel had the same side, but it has ended.
	if got := must(r.Neighbours(a.ID)); !reflect.DeepEqual(got, []string{parts[0].ID}) {
		t.Errorf("neighbours of %s = %v", a.ID, got)
	}
	if _, err := r.Subdivide("ann", b.ID, []geo.Polygon{plot(t, 10, 0, 5, 10), plot(t, 15, 0, 5, 10)}); !errors.Is(err, ErrNotActive) {
		t.Errorf("dividing twice: got %v", err)
	}
	m := must(r.Merge("ann", []string{a.ID, parts[0].ID}, "D-4"))
	if m.Title != "D-4" || !reflect.DeepEqual(m.Parents, []string{a.ID, parts[0].ID}) {
		t.Errorf("merged = %+v", m)
	}
	if n := len(r.Active()); n != 2 {
		t.Errorf("%d active parcels, want 2", n)
	}
	// The ground of an ended parcel is still claimed by what replaced it.
	if _, err := r.Register("bob", "Elm Farm", "D-3", plot(t, 0, 0, 10, 10)); !errors.Is(err, ErrOverlap) || !strings.Contains(err.Error(), m.ID) {
		t.Errorf("overlap with the merged parcel: got %v", err)
	}
	var ops []Op
	for _, e := range must(r.History(m.ID)) {
		ops = append(ops, e.Op)
	}
	if want := []Op{OpRegister, OpRegister, OpSubdivide, OpMerge}; !reflect.DeepEqual(ops, want) {
		t.Errorf("history = %v, want %v", ops, want)
	}
}

func TestTransfer(t *testing.T) {
	r := New()
	p := must(r.Register("ann", "Oak Farm", "D-1", plot(t, 0, 0, 10, 10)))
	halves := []geo.Polygon{plot(t, 0, 0, 5, 10), plot(t, 5, 0, 5, 10)}
	tr := must(r.RequestTransfer("Ann", p.ID, "Elm Farm", "D-2"))

	if got := must(r.Parcel(p.ID)); got.Owner != "Oak Farm" {
		t.Error("a request alone changed the owner")
	}
	if _, err := r.RequestTransfer("ann", p.ID, "Ash Farm", "D-3"); !errors.Is(err, ErrPending) {
		t.Errorf("second request: got %v", err)
	}
	if _, err := r.Subdivide("ann", p.ID, halves); !errors.Is(err, ErrPending) {
		t.Errorf("dividing during a transfer: got %v", err)
	}
	if _, err := r.Approve(" ANN ", tr.ID); !errors.Is(err, ErrSamePerson) {
		t.Errorf("approving your own request: got %v", err)
	}
	if got := must(r.Approve("bob", tr.ID)); got.State != "approved" || got.DecidedBy != "bob" {
		t.Errorf("transfer = %+v", got)
	}
	if got := must(r.Parcel(p.ID)); got.Owner != "Elm Farm" || got.Title != "D-2" {
		t.Errorf("parcel = %+v", got)
	}
	if _, err := r.Reject("bob", tr.ID, "late"); !errors.Is(err, ErrDecided) {
		t.Errorf("deciding twice: got %v", err)
	}
	tr = must(r.RequestTransfer("ann", p.ID, "Ash Farm", "D-3"))
	if _, err := r.Reject("bob", tr.ID, " "); !errors.Is(err, ErrInput) {
		t.Errorf("rejecting without a reason: got %v", err)
	}
	must(r.Reject("bob", tr.ID, "the deed is not signed"))
	if got := must(r.Parcel(p.ID)); got.Owner != "Elm Farm" {
		t.Error("a rejected transfer changed the owner")
	}
	must(r.Subdivide("ann", p.ID, halves))
	if n := len(must(r.History(p.ID))); n != 6 {
		t.Errorf("history has %d entries, want 6", n)
	}
}

func TestRefusals(t *testing.T) {
	r := New()
	a := must(r.Register("ann", "Oak Farm", "D-1", plot(t, 0, 0, 10, 10)))
	b := must(r.Register("ann", "Elm Farm", "D-2", plot(t, 10, 0, 10, 10)))
	c := must(r.Register("ann", "Oak Farm", "D-3", plot(t, 40, 0, 10, 10)))
	a2 := must(r.Register("ann", "Oak Farm", "D-4", plot(t, 0, 10, 10, 10)))
	head := r.Head()
	free := plot(t, 60, 0, 1, 1)
	for name, tc := range map[string]struct {
		call func() error
		want error
	}{
		"no person":         {func() error { _, err := r.Register(" ", "o", "t", free); return err }, ErrInput},
		"no deed":           {func() error { _, err := r.Register("ann", "o", "", free); return err }, ErrInput},
		"line break":        {func() error { _, err := r.Register("ann", "o\nx", "t", free); return err }, ErrInput},
		"bad UTF-8":         {func() error { _, err := r.Register("ann", "o\xff", "t", free); return err }, ErrInput},
		"very long":         {func() error { _, err := r.Register("ann", strings.Repeat("o", 201), "t", free); return err }, ErrInput},
		"no shape":          {func() error { _, err := r.Register("ann", "o", "t", geo.Polygon{}); return err }, ErrInput},
		"empty part":        {func() error { _, err := r.Subdivide("ann", a.ID, make([]geo.Polygon, 2)); return err }, ErrInput},
		"one part":          {func() error { _, err := r.Subdivide("ann", a.ID, []geo.Polygon{plot(t, 0, 0, 10, 10)}); return err }, ErrInput},
		"unknown":           {func() error { _, err := r.Subdivide("ann", "P-9", nil); return err }, ErrNotFound},
		"no deed for merge": {func() error { _, err := r.Merge("ann", []string{a.ID, a2.ID}, " "); return err }, ErrInput},
		"merge of one":      {func() error { _, err := r.Merge("ann", []string{a.ID}, "t"); return err }, ErrInput},
		"merge of twins":    {func() error { _, err := r.Merge("ann", []string{a.ID, a.ID}, "t"); return err }, ErrInput},
		"two owners":        {func() error { _, err := r.Merge("ann", []string{a.ID, b.ID}, "t"); return err }, ErrOwners},
		"merge apart":       {func() error { _, err := r.Merge("ann", []string{a.ID, c.ID}, "t"); return err }, geo.ErrNotOnePiece},
		"to the owner":      {func() error { _, err := r.RequestTransfer("ann", a.ID, "Oak Farm", "t"); return err }, ErrInput},
		"no transfer":       {func() error { _, err := r.Approve("ann", "T-9"); return err }, ErrNotFound},
	} {
		if err := tc.call(); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", name, err, tc.want)
		}
	}
	if r.Head() != head || len(r.Active()) != 4 {
		t.Error("a refused request changed the registry")
	}
}

func TestOneWinnerForTheSameGround(t *testing.T) {
	r := New()
	shape := plot(t, 0, 0, 10, 10)
	var wg sync.WaitGroup
	wins := make(chan string, 50)
	for range 50 {
		wg.Go(func() {
			if p, err := r.Register("ann", "Oak Farm", "D-1", shape); err == nil {
				wins <- p.ID
			}
			r.Active()
			r.Journal()
		})
	}
	wg.Wait()
	if len(wins) != 1 {
		t.Fatalf("%d claims to the same ground succeeded", len(wins))
	}
	tr := must(r.RequestTransfer("ann", <-wins, "Elm Farm", "D-2"))
	done := make(chan bool, 50)
	for range 50 {
		wg.Go(func() {
			if _, err := r.Approve("bob", tr.ID); err == nil {
				done <- true
			}
		})
	}
	wg.Wait()
	if len(done) != 1 || len(r.Journal()) != 3 {
		t.Fatalf("the transfer was approved %d times", len(done))
	}
}

func TestReturnedValuesAreCopies(t *testing.T) {
	r := New()
	a := must(r.Register("ann", "Oak Farm", "D-1", plot(t, 0, 0, 10, 10)))
	must(r.Subdivide("ann", a.ID, []geo.Polygon{plot(t, 0, 0, 5, 10), plot(t, 5, 0, 5, 10)}))
	r.Active()[0].Parents[0] = "changed"
	r.Journal()[1].Created[0] = "changed"
	r.Journal()[0].Shapes[0] = geo.Polygon{}
	if r.Active()[0].Parents[0] != a.ID || r.Journal()[1].Created[0] != "P-0002" || r.Journal()[0].Shapes[0].Vertices() != 4 {
		t.Error("a caller could change the registry from outside")
	}
}

// sample fills a file with one entry of every kind.
func sample(t *testing.T) (path string, r *Registry) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "land.jsonl")
	r = must(Open(path))
	t.Cleanup(func() { r.Close() })
	a := must(r.Register("ann", "Oak & <Sons>", "D-1", plot(t, 0, 0, 10, 10)))
	b := must(r.Register("ann", "Oak & <Sons>", "D-2", plot(t, 10, 0, 10, 10)))
	parts := must(r.Subdivide("ann", b.ID, []geo.Polygon{plot(t, 10, 0, 5, 10), plot(t, 15, 0, 5, 10)}))
	must(r.Merge("ann", []string{a.ID, parts[0].ID}, "D-3"))
	must(r.Approve("bob", must(r.RequestTransfer("ann", parts[1].ID, "Elm Farm", "D-4")).ID))
	must(r.Reject("bob", must(r.RequestTransfer("ann", parts[1].ID, "Ash Farm", "D-5")).ID, "no deed"))
	return path, r
}

func TestReopenGivesTheSameRegistry(t *testing.T) {
	path, r := sample(t)
	again := must(Open(path))
	defer again.Close()
	if !reflect.DeepEqual(again.Active(), r.Active()) || !reflect.DeepEqual(again.Transfers(), r.Transfers()) ||
		!reflect.DeepEqual(again.Journal(), r.Journal()) {
		t.Error("the registry changed when it was opened again")
	}
}

func TestOpenFindsEveryChange(t *testing.T) {
	path, _ := sample(t)
	good := must(os.ReadFile(path))
	try := func(data []byte) error { _, err := Read(bytes.NewReader(data)); return err }
	random := rand.New(rand.NewPCG(5, 6))
	for range 1500 {
		bad := bytes.Clone(good)
		at := random.IntN(len(bad))
		bad[at] ^= byte(1 + random.IntN(127))
		if try(bad) == nil {
			t.Fatalf("byte %d changed from %q to %q and nothing noticed", at, good[at], bad[at])
		}
	}
	lines := bytes.SplitAfter(good, []byte("\n"))
	lines = lines[:len(lines)-1]
	for i := range len(lines) - 1 {
		missing := append(append([][]byte{}, lines[:i]...), lines[i+1:]...)
		if try(bytes.Join(missing, nil)) == nil {
			t.Errorf("entry %d was removed and nothing noticed", i+1)
		}
		swapped := append([][]byte{}, lines...)
		swapped[i], swapped[i+1] = swapped[i+1], swapped[i]
		if try(bytes.Join(swapped, nil)) == nil {
			t.Errorf("entries %d and %d were swapped and nothing noticed", i+1, i+2)
		}
	}
	for name, change := range map[string][2]string{
		"spare field": {`{"seq":1,`, `{"note":"x","seq":1,`},
		"other case":  {`"seq":1,`, `"SEQ":1,`},
		"double key":  {`"seq":1,`, `"seq":7,"seq":1,`},
	} {
		if try(bytes.Replace(good, []byte(change[0]), []byte(change[1]), 1)) == nil {
			t.Errorf("%s: nothing noticed", name)
		}
	}
	if err := try(good); err != nil {
		t.Errorf("the good file: %v", err)
	}
}

// Someone who writes a consistent chain by hand still cannot break the rules.
func TestOpenAppliesTheRules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "land.jsonl")
	r := New()
	must(r.Register("ann", "Oak Farm", "D-1", plot(t, 0, 0, 10, 10)))
	first := r.Journal()[0]
	second := first
	second.Seq, second.Created, second.Prev = 2, []string{"P-0002"}, first.Hash
	if err := second.seal(); err != nil {
		t.Fatal(err)
	}
	f := must(os.Create(path))
	w := &Registry{file: f}
	if err := errors.Join(w.write(must(json.Marshal(first))), w.write(must(json.Marshal(second))), f.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); !errors.Is(err, ErrOverlap) {
		t.Errorf("got %v, want ErrOverlap", err)
	}
}

func TestCutOffLastLineIsSetAside(t *testing.T) {
	path, r := sample(t)
	good := must(os.ReadFile(path))
	n := len(r.Journal())
	last := bytes.LastIndexByte(good[:len(good)-1], '\n') + 1
	for _, end := range []int{last + 1, last + 5, last + 40, len(good) - 2} {
		cut := good[:end]
		if err := os.WriteFile(path, cut, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(bytes.NewReader(cut)); !errors.Is(err, ErrJournal) {
			t.Errorf("Read must report it: got %v", err)
		}
		again := must(Open(path))
		if got := len(again.Journal()); got != n-1 {
			t.Fatalf("%d entries, want %d", got, n-1)
		}
		if saved, _ := os.ReadFile(again.CutOff()); !bytes.Equal(saved, good[last:end]) {
			t.Errorf("set aside %q, want %q", saved, good[last:end])
		}
		must(again.Register("ann", "Oak Farm", "D-9", plot(t, 50, 0, 10, 10)))
		again.Close()
		third := must(Open(path))
		if got := len(third.Journal()); got != n || third.CutOff() != "" {
			t.Errorf("%d entries after writing again, want %d; set aside: %q", got, n, third.CutOff())
		}
		third.Close()
	}
}

// An editor may drop the last line end. The entry itself is whole.
func TestLastEntryWithoutLineEndIsKept(t *testing.T) {
	path, r := sample(t)
	good := must(os.ReadFile(path))
	if err := os.WriteFile(path, good[:len(good)-1], 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Read(bytes.NewReader(good[:len(good)-1])); err != nil || got.Head() != r.Head() {
		t.Errorf("Read lost the last entry: %v", err)
	}
	again := must(Open(path))
	defer again.Close()
	if again.Head() != r.Head() || again.CutOff() != "" {
		t.Error("Open lost the last entry")
	}
	if !bytes.Equal(must(os.ReadFile(path)), good) {
		t.Error("the line end was not put back")
	}
	must(again.Register("ann", "Oak Farm", "D-9", plot(t, 50, 0, 10, 10)))
	if got := must(Read(bytes.NewReader(must(os.ReadFile(path))))); got.Head() != again.Head() {
		t.Error("the next entry was not written correctly")
	}
}

func TestOpenLeavesOtherFilesAlone(t *testing.T) {
	_, r := sample(t)
	good := file(r.Journal()) // 8 entries
	for name, data := range map[string][]byte{
		"GeoJSON on one line":       []byte(`{"type":"FeatureCollection","features":[]}`),
		"GeoJSON cut off":           []byte(`{"type":"FeatureCollection","fea`),
		"plain text":                []byte("milk, bread"),
		"text with a line end":      []byte("milk\nbread"),
		"binary":                    {0, 1, 2, 3},
		"text after good entries":   append(bytes.Clone(good), "milk, bread"...),
		"wrong number":              []byte(`{"seq":7,"at":"2026`),
		"number that starts right":  []byte(`{"seq":11,"at":"2026`),
		"Windows line ends":         bytes.ReplaceAll(good, []byte("}\n"), []byte("}\r\n")),
		"altered, without line end": bytes.Replace(good[:len(good)-1], []byte("no deed"), []byte("no need"), 1),
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "file")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		r, err := Open(path)
		if !errors.Is(err, ErrJournal) {
			t.Errorf("%s: got %v, want ErrJournal", name, err)
		}
		if name == "Windows line ends" && err != nil && !strings.Contains(err.Error(), "CR LF") {
			t.Errorf("%s: the message does not say so: %v", name, err)
		}
		if err == nil {
			r.Close()
		}
		if !bytes.Equal(must(os.ReadFile(path)), data) {
			t.Errorf("%s: the file was changed", name)
		}
		if n := len(must(os.ReadDir(dir))); n != 1 {
			t.Errorf("%s: %d files, want 1", name, n)
		}
	}
}

func TestFailedWriteChangesNothing(t *testing.T) {
	path, r := sample(t)
	head, active := r.Head(), r.Active()

	other := must(Open(path)) // a second process on the same file
	must(other.Register("eve", "Eve", "D-7", plot(t, 50, 0, 10, 10)))
	other.Close()
	if _, err := r.Register("ann", "Oak Farm", "D-8", plot(t, 50, 0, 10, 10)); !errors.Is(err, ErrJournal) {
		t.Errorf("the file had changed: got %v", err)
	}
	r.Close()
	if _, err := r.Register("ann", "Oak Farm", "D-8", plot(t, 50, 0, 10, 10)); !errors.Is(err, ErrJournal) {
		t.Errorf("the file was closed: got %v", err)
	}
	if r.Head() != head || !reflect.DeepEqual(r.Active(), active) {
		t.Error("a failed write changed the registry")
	}
	must(Open(path)).Close()
}

// badDisk fails when it is told to, after some bytes have been written.
type badDisk struct {
	disk
	failWrite, failSync bool
	syncs               int
}

func (d *badDisk) WriteAt(b []byte, at int64) (int, error) {
	if d.failWrite {
		n, _ := d.disk.WriteAt(b[:len(b)/2], at)
		return n, errors.New("disk full")
	}
	return d.disk.WriteAt(b, at)
}

func (d *badDisk) Sync() error {
	d.syncs++
	if d.failSync {
		return errors.New("disk error")
	}
	return d.disk.Sync()
}

func TestFailedWriteIsCutBack(t *testing.T) {
	path, r := sample(t)
	good := must(os.ReadFile(path))
	bad := &badDisk{disk: r.file}
	r.file = bad
	for _, f := range [][2]bool{{true, false}, {false, true}} {
		bad.failWrite, bad.failSync = f[0], f[1]
		if _, err := r.Register("ann", "Oak Farm", "D-8", plot(t, 50, 0, 10, 10)); !errors.Is(err, ErrJournal) {
			t.Errorf("got %v, want ErrJournal", err)
		}
		if !bytes.Equal(must(os.ReadFile(path)), good) {
			t.Error("a failed write left something in the file")
		}
	}
	bad.failWrite, bad.failSync, bad.syncs = false, false, 0
	must(r.Register("ann", "Oak Farm", "D-8", plot(t, 50, 0, 10, 10)))
	if bad.syncs != 1 {
		t.Errorf("the entry was confirmed after %d syncs, want 1", bad.syncs)
	}
}

func BenchmarkRegisterAmong10000(b *testing.B) {
	r := New()
	for i := range 10_000 {
		must(r.Register("ann", "Oak Farm", "D", plot(b, 2*(i%100), 2*(i/100), 1, 1)))
	}
	e := Entry{Op: OpRegister, By: "ann", Owner: "Oak Farm", Title: "D", Shapes: []geo.Polygon{plot(b, 300, 0, 1, 1)}}
	for b.Loop() {
		if _, err := r.plan(&e); err != nil {
			b.Fatal(err)
		}
	}
}
