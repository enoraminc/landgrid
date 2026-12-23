// Package registry keeps a register of land parcels in which no two active
// parcels claim the same ground, apart from rounding.
//
// Every change is one entry in an append-only journal, and the state is
// nothing but the result of replaying that journal. See Open.
package registry

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/enoraminc/landgrid/geo"
)

// Reasons that the registry refuses a request. Errors about shapes come from
// package geo.
var (
	ErrNotFound   = errors.New("not found")
	ErrOverlap    = errors.New("the ground is already claimed")
	ErrNotActive  = errors.New("the parcel is no longer active")
	ErrPending    = errors.New("a transfer of the parcel is waiting for a decision")
	ErrDecided    = errors.New("the transfer has already been decided")
	ErrSamePerson = errors.New("the person who asked for a transfer may not approve it")
	ErrOwners     = errors.New("the parcels have different owners")
	ErrInput      = errors.New("invalid input")
	ErrReplay     = errors.New("the journal could not be read again after this change")
)

// State is where a parcel is in its life. Only active parcels claim ground.
type State string

// The states of a parcel.
const (
	Active     State = "active"
	Subdivided State = "subdivided"
	Merged     State = "merged"
)

// Parcel is one piece of land in the register.
type Parcel struct {
	ID      string      `json:"id"`
	Owner   string      `json:"owner"`
	Title   string      `json:"title"` // reference to the deed on paper
	State   State       `json:"state"`
	Parents []string    `json:"parents,omitempty"` // the parcels it was made from
	AreaSqM float64     `json:"areaSqM"`
	Shape   geo.Polygon `json:"shape"`

	pending string // the transfer that is waiting for a decision
}

// Transfer is a request to give a parcel to a new owner.
type Transfer struct {
	ID          string `json:"id"`
	Parcel      string `json:"parcel"`
	From        string `json:"from"`
	To          string `json:"to"`
	Title       string `json:"title"` // reference to the new deed
	RequestedBy string `json:"requestedBy"`
	State       string `json:"state"` // pending, approved or rejected
	DecidedBy   string `json:"decidedBy,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// Registry is safe for use by several goroutines at once. One lock covers
// each check together with the change that depends on it, so two people
// cannot claim the same ground at the same moment.
type Registry struct {
	mu        sync.RWMutex
	now       func() time.Time
	parcels   map[string]*Parcel
	transfers map[string]*Transfer
	order     []*Parcel   // all parcels, oldest first
	offers    []*Transfer // all transfers, oldest first
	journal   []Entry
	file      disk // nil when the registry is only in memory
	size      int64
	cutOff    string // see CutOff
}

// disk is what the registry needs from its journal file.
type disk interface {
	io.WriterAt
	io.Closer
	Stat() (os.FileInfo, error)
	Sync() error
	Truncate(size int64) error
}

// New returns an empty registry that lives in memory only.
func New() *Registry {
	return &Registry{now: time.Now, parcels: map[string]*Parcel{}, transfers: map[string]*Transfer{}}
}

// Register claims ground for an owner. It fails if any of it is inside
// another active parcel. Touching a neighbour is fine. Where the shape is
// within geo.Tolerance of a neighbour, it is lined up with the boundary that
// was registered first, and stored as geo.Adjoin returns it.
func (r *Registry) Register(by, owner, title string, shape geo.Polygon) (Parcel, error) {
	out, err := r.do(Entry{Op: OpRegister, By: by, Owner: owner, Title: title, Shapes: []geo.Polygon{shape}})
	return first(out, err)
}

// Subdivide replaces a parcel with parts that cover the same ground. The
// parts may be off by geo.Tolerance. They are stored as geo.Fit returns them,
// with new corners put on the sides of the parcel.
func (r *Registry) Subdivide(by, id string, parts []geo.Polygon) ([]Parcel, error) {
	return r.do(Entry{Op: OpSubdivide, By: by, Parcels: []string{id}, Shapes: slices.Clone(parts)})
}

// Merge replaces parcels of one owner that share sides with a single parcel
// under a new deed. The shape is worked out from the parcels, and it may not
// reach into any other parcel.
func (r *Registry) Merge(by string, ids []string, title string) (Parcel, error) {
	out, err := r.do(Entry{Op: OpMerge, By: by, Parcels: slices.Clone(ids), Title: title})
	return first(out, err)
}

// RequestTransfer asks for a parcel to go to a new owner. The parcel cannot
// be divided, merged or offered again until someone decides.
func (r *Registry) RequestTransfer(by, id, to, title string) (Transfer, error) {
	return r.doTransfer(Entry{Op: OpRequest, By: by, Parcels: []string{id}, Owner: to, Title: title})
}

// Approve completes a transfer. It must be done by someone other than the
// person who asked for it.
func (r *Registry) Approve(by, transfer string) (Transfer, error) {
	return r.doTransfer(Entry{Op: OpApprove, By: by, Transfer: transfer})
}

// Reject ends a transfer and leaves the parcel with its owner.
func (r *Registry) Reject(by, transfer, reason string) (Transfer, error) {
	return r.doTransfer(Entry{Op: OpReject, By: by, Transfer: transfer, Reason: reason})
}

func first(p []Parcel, err error) (Parcel, error) {
	if err != nil {
		return Parcel{}, err
	}
	return p[0], nil
}

// do carries out a request and returns the parcels that it created.
func (r *Registry) do(e Entry) ([]Parcel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, err := r.commit(e)
	if err != nil {
		return nil, err
	}
	out := make([]Parcel, len(e.Created))
	for i, id := range e.Created {
		out[i] = r.parcels[id].copy()
	}
	return out, nil
}

func (r *Registry) doTransfer(e Entry) (Transfer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, err := r.commit(e)
	if err != nil {
		return Transfer{}, err
	}
	return *r.transfers[e.Transfer], nil
}

// plan checks a request against the current state. It fills in what follows
// from the request, such as new parcel numbers, and returns the change to
// make. It changes nothing itself. Live requests and replayed entries both go
// through it, so a journal cannot hold anything that the rules forbid.
func (r *Registry) plan(e *Entry) (change func(), err error) {
	if err := cleanText("by", &e.By); err != nil {
		return nil, err
	}
	switch e.Op {
	case OpRegister:
		return r.planRegister(e)
	case OpSubdivide:
		return r.planSubdivide(e)
	case OpMerge:
		return r.planMerge(e)
	case OpRequest:
		return r.planRequest(e)
	case OpApprove, OpReject:
		return r.planDecision(e)
	}
	return nil, fmt.Errorf("%w: unknown operation %q", ErrInput, e.Op)
}

func (r *Registry) planRegister(e *Entry) (func(), error) {
	if err := errors.Join(cleanText("owner", &e.Owner), cleanText("title", &e.Title)); err != nil {
		return nil, err
	}
	if len(e.Shapes) != 1 || e.Shapes[0].Vertices() == 0 {
		return nil, fmt.Errorf("%w: a parcel needs one shape", ErrInput)
	}
	others := r.others(nil)
	shape, err := geo.Adjoin(e.Shapes[0], shapes(others))
	if err != nil {
		// A shape deep inside another cannot be lined up, so say what is wrong.
		for _, p := range others {
			if geo.Relate(e.Shapes[0], p.Shape) == geo.Overlap {
				return nil, fmt.Errorf("%w by parcel %s", ErrOverlap, p.ID)
			}
		}
		return nil, err
	}
	e.Shapes = []geo.Polygon{shape}
	return r.replace(e, nil, e.Owner, e.Title, "")
}

func (r *Registry) planSubdivide(e *Entry) (func(), error) {
	olds, err := r.sources(e.Parcels)
	if err != nil {
		return nil, err
	}
	if len(olds) != 1 || len(e.Shapes) < 2 {
		return nil, fmt.Errorf("%w: a subdivision needs one parcel and at least two parts", ErrInput)
	}
	for _, s := range e.Shapes {
		if s.Vertices() == 0 {
			return nil, fmt.Errorf("%w: a part has no shape", ErrInput)
		}
	}
	// Keep the fitted shapes, not the ones that were sent. They are on the lines
	// of the parcel, and only then can a later merge undo the cut.
	if e.Shapes, err = geo.Fit(olds[0].Shape, e.Shapes, shapes(r.others(olds))); err != nil {
		return nil, err
	}
	return r.replace(e, olds, olds[0].Owner, olds[0].Title, Subdivided)
}

func (r *Registry) planMerge(e *Entry) (func(), error) {
	if err := cleanText("title", &e.Title); err != nil {
		return nil, err
	}
	olds, err := r.sources(e.Parcels)
	if err != nil {
		return nil, err
	}
	if len(olds) < 2 {
		return nil, fmt.Errorf("%w: a merge needs at least two parcels", ErrInput)
	}
	for _, p := range olds {
		if p.Owner != olds[0].Owner {
			return nil, fmt.Errorf("%w: %s and %s", ErrOwners, olds[0].ID, p.ID)
		}
	}
	whole, err := geo.Union(shapes(olds))
	if err != nil {
		return nil, err
	}
	e.Shapes = []geo.Polygon{whole}
	return r.replace(e, olds, olds[0].Owner, e.Title, Merged)
}

// sources looks up the parcels that an operation uses up.
func (r *Registry) sources(ids []string) ([]*Parcel, error) {
	out := make([]*Parcel, len(ids))
	for i, id := range ids {
		if slices.Contains(ids[:i], id) {
			return nil, fmt.Errorf("%w: parcel %s is listed twice", ErrInput, id)
		}
		p, err := r.free(id)
		if err != nil {
			return nil, err
		}
		out[i] = p
	}
	return out, nil
}

// free returns an active parcel that has no transfer waiting.
func (r *Registry) free(id string) (*Parcel, error) {
	p, ok := r.parcels[id]
	if !ok {
		return nil, fmt.Errorf("parcel %q: %w", id, ErrNotFound)
	}
	if p.State != Active {
		return nil, fmt.Errorf("%w: %s was %s", ErrNotActive, id, p.State)
	}
	if p.pending != "" {
		return nil, fmt.Errorf("%w: %s", ErrPending, p.pending)
	}
	return p, nil
}

// others returns the active parcels that an operation does not use up.
func (r *Registry) others(olds []*Parcel) []*Parcel {
	var out []*Parcel
	for _, p := range r.order {
		if p.State == Active && !slices.Contains(olds, p) {
			out = append(out, p)
		}
	}
	return out
}

func shapes(parcels []*Parcel) []geo.Polygon {
	out := make([]geo.Polygon, len(parcels))
	for i, p := range parcels {
		out[i] = p.Shape
	}
	return out
}

// replace numbers the new parcels and returns the change that adds them and
// ends the old ones. Every new shape comes through here, so this is where each
// one is compared with all other active parcels.
func (r *Registry) replace(e *Entry, olds []*Parcel, owner, title string, end State) (func(), error) {
	for _, p := range r.others(olds) {
		for _, s := range e.Shapes {
			if geo.RelateLinedUp(s, p.Shape) == geo.Overlap {
				return nil, fmt.Errorf("%w by parcel %s", ErrOverlap, p.ID)
			}
		}
	}
	e.Created = nil
	fresh := make([]*Parcel, len(e.Shapes))
	for i, s := range e.Shapes {
		id := fmt.Sprintf("P-%04d", len(r.order)+i+1)
		e.Created = append(e.Created, id)
		fresh[i] = &Parcel{
			ID: id, Owner: owner, Title: title, State: Active,
			Parents: slices.Clone(e.Parcels), AreaSqM: s.AreaSqM(), Shape: s,
		}
	}
	return func() {
		for _, p := range olds {
			p.State = end
		}
		for _, p := range fresh {
			r.parcels[p.ID] = p
			r.order = append(r.order, p)
		}
	}, nil
}

func (r *Registry) planRequest(e *Entry) (func(), error) {
	if err := errors.Join(cleanText("owner", &e.Owner), cleanText("title", &e.Title)); err != nil {
		return nil, err
	}
	olds, err := r.sources(e.Parcels)
	if err != nil {
		return nil, err
	}
	if len(olds) != 1 {
		return nil, fmt.Errorf("%w: a transfer is for one parcel", ErrInput)
	}
	if olds[0].Owner == e.Owner {
		return nil, fmt.Errorf("%w: %s already owns the parcel", ErrInput, e.Owner)
	}
	e.Transfer = fmt.Sprintf("T-%04d", len(r.offers)+1)
	t := &Transfer{
		ID: e.Transfer, Parcel: olds[0].ID, From: olds[0].Owner, To: e.Owner,
		Title: e.Title, RequestedBy: e.By, State: "pending",
	}
	return func() {
		r.transfers[t.ID] = t
		r.offers = append(r.offers, t)
		olds[0].pending = t.ID
	}, nil
}

func (r *Registry) planDecision(e *Entry) (func(), error) {
	t, ok := r.transfers[e.Transfer]
	if !ok {
		return nil, fmt.Errorf("transfer %q: %w", e.Transfer, ErrNotFound)
	}
	if t.State != "pending" {
		return nil, fmt.Errorf("%w: %s was %s", ErrDecided, t.ID, t.State)
	}
	p := r.parcels[t.Parcel]
	if e.Op == OpReject {
		if err := cleanText("reason", &e.Reason); err != nil {
			return nil, err
		}
		return func() {
			t.State, t.DecidedBy, t.Reason = "rejected", e.By, e.Reason
			p.pending = ""
		}, nil
	}
	if strings.EqualFold(e.By, t.RequestedBy) {
		return nil, ErrSamePerson
	}
	return func() {
		t.State, t.DecidedBy = "approved", e.By
		p.Owner, p.Title, p.pending = t.To, t.Title, ""
	}, nil
}

// cleanText trims a value and refuses it if it is empty, very long or not
// plain text.
func cleanText(name string, s *string) error {
	*s = strings.TrimSpace(*s)
	switch {
	case *s == "":
		return fmt.Errorf("%w: %s is missing", ErrInput, name)
	case len(*s) > 200:
		return fmt.Errorf("%w: %s is longer than 200 bytes", ErrInput, name)
	case !utf8.ValidString(*s) || strings.ContainsFunc(*s, func(c rune) bool { return !unicode.IsPrint(c) }):
		return fmt.Errorf("%w: %s has characters that cannot be printed", ErrInput, name)
	}
	return nil
}

func (p *Parcel) copy() Parcel {
	c := *p
	c.Parents = slices.Clone(p.Parents)
	return c
}

// Active returns the parcels that claim ground now.
func (r *Registry) Active() []Parcel {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []Parcel{}
	for _, p := range r.order {
		if p.State == Active {
			out = append(out, p.copy())
		}
	}
	return out
}

// Parcel returns one parcel, active or not.
func (r *Registry) Parcel(id string) (Parcel, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.parcels[id]
	if !ok {
		return Parcel{}, fmt.Errorf("parcel %q: %w", id, ErrNotFound)
	}
	return p.copy(), nil
}

// Neighbours returns the numbers of the active parcels that share a length of
// boundary with a parcel. Meeting at a corner is not enough.
func (r *Registry) Neighbours(id string) ([]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.parcels[id]
	if !ok {
		return nil, fmt.Errorf("parcel %q: %w", id, ErrNotFound)
	}
	out := []string{}
	for _, q := range r.order {
		if q.State == Active && q.ID != id && geo.RelateLinedUp(p.Shape, q.Shape) == geo.Side {
			out = append(out, q.ID)
		}
	}
	return out, nil
}

// Transfers returns all transfers, oldest first.
func (r *Registry) Transfers() []Transfer {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []Transfer{}
	for _, t := range r.offers {
		out = append(out, *t)
	}
	return out
}
