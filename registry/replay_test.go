package registry

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/enoraminc/landgrid/geo"
)

// reopened is a register with a journal file. Each accepted request must be
// readable from that file, by a second register that has seen nothing else.
type reopened struct {
	*Registry
	path   string
	second *Registry
	done   map[Op]int
	no     int
}

func startReopened(t *testing.T) *reopened {
	t.Helper()
	path := filepath.Join(t.TempDir(), "land.jsonl")
	r := &reopened{Registry: must(Open(path)), path: path, second: New(), done: map[Op]int{}}
	t.Cleanup(func() { r.Close() })
	return r
}

// after looks at the result of one request. The rules must give the same
// answer again by themselves, so ErrReplay is a failure here too.
func (r *reopened) after(t *testing.T, err error) bool {
	t.Helper()
	if errors.Is(err, ErrReplay) {
		t.Fatalf("only the last check stopped a request that could not be read back: %v", err)
	}
	if err != nil {
		r.no++
		return false
	}
	e := r.journal[len(r.journal)-1]
	r.done[e.Op]++
	line := bytes.TrimSuffix(file([]Entry{e}), []byte("\n"))
	if err := r.second.replayLine(line); err != nil {
		t.Fatalf("entry %d (%s) was accepted and cannot be read back: %v", e.Seq, e.Op, err)
	}
	return true
}

// finish opens the file itself and compares everything, also the line of
// every side.
func (r *reopened) finish(t *testing.T) {
	t.Helper()
	again, err := Open(r.path)
	if err != nil {
		t.Fatalf("the file cannot be opened again: %v", err)
	}
	defer again.Close()
	if !reflect.DeepEqual(again.order, r.order) || !reflect.DeepEqual(again.offers, r.offers) || !reflect.DeepEqual(again.journal, r.journal) {
		t.Fatal("the register is not the same after opening it again")
	}
}

// shapeOf builds a shape from whole nano-degrees, so that a test can put a corner
// exactly where it wants it, also across 180 degrees.
func shapeOf(corners ...grid) (geo.Polygon, error) {
	var ring []spot
	for _, c := range append(slices.Clone(corners), corners[0]) {
		if c.x > 180e9 {
			c.x -= 360e9
		}
		ring = append(ring, spot{float64(c.x) / 1e9, float64(c.y) / 1e9})
	}
	return geo.New([][]spot{ring})
}

// dense puts n corners on the sides of a rectangle, evenly on all four.
func dense(x0, y0, x1, y1 int64, n int) []grid {
	c := [4]grid{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}
	var out []grid
	for i, a := range c {
		b, m := c[(i+1)%4], int64((n+i)/4)
		for k := range m {
			out = append(out, grid{a.x + (b.x-a.x)*k/m, a.y + (b.y-a.y)*k/m})
		}
	}
	return out
}

// A subdivision adds the corners of the parcel to the parts. The limit of 4,000
// corners is for the parcel and the parts as they are stored, because those are
// what is counted when the journal is read.
func TestSubdivideAtTheLimitOfCorners(t *testing.T) {
	t.Parallel()
	const x, y, s = 10_000_000_000, -10_000_000_000, 4_000_000
	for n, ok := range map[int]bool{1600: true, 1996: true, 1998: true, 1999: false, 2000: false} {
		r := startReopened(t)
		p, err := r.Register("ann", "Ann", "D", must(shapeOf(dense(x, y, x+s, y+s, n)...)))
		if !r.after(t, err) {
			t.Fatal(err)
		}
		m := int64(x + s/2 + s/int64(n)*2) // half-way between two corners of the parcel
		_, err = r.Subdivide("ann", p.ID, []geo.Polygon{
			must(shapeOf(grid{x, y}, grid{m, y}, grid{m, y + s}, grid{x, y + s})),
			must(shapeOf(grid{m, y}, grid{x + s, y}, grid{x + s, y + s}, grid{m, y + s}))})
		if r.after(t, err) != ok || err != nil && !errors.Is(err, geo.ErrInvalid) {
			t.Errorf("%d corners: got %v", n, err)
		}
		r.finish(t)
	}
}

// The merged parcel may not have more corners than a parcel can have.
func TestMergeAtTheLimitOfCorners(t *testing.T) {
	t.Parallel()
	const x, y, s = 10_000_000_000, -10_000_000_000, 1_000_000
	for n, ok := range map[int]bool{1000: true, 1332: true, 1340: false, 2000: false} {
		r := startReopened(t)
		var ids []string
		for i := range int64(2) {
			p, err := r.Register("ann", "Ann", "D", must(shapeOf(dense(x+i*s, y, x+i*s+s, y+s, n)...)))
			if !r.after(t, err) {
				t.Fatal(err)
			}
			ids = append(ids, p.ID)
		}
		_, err := r.Merge("ann", ids, "D")
		if r.after(t, err) != ok || err != nil && !errors.Is(err, geo.ErrInvalid) {
			t.Errorf("%d corners each: got %v", n, err)
		}
		r.finish(t)
	}
}

// tuned returns steps between two corners that are 2 cm long to within a few
// micrometres. Which of them are shorter than 2 cm depends on the latitude at
// which a degree is measured, even inside one parcel.
func tuned(lat int64, within float64) (out []grid) {
	east, north := perUnit(lat)
	defer func() {
		if len(out) < 8 {
			out = tuned(lat, 2*within)
		}
	}()
	for x := range int64(.0201/east) + 1 {
		y := int64(math.Round(math.Sqrt(max(0, .0004-float64(x)*east*float64(x)*east)) / north))
		for _, y := range []int64{y - 1, y, y + 1} {
			if math.Abs(math.Hypot(float64(x)*east, float64(y)*north)-.02) < within {
				out = append(out, grid{x, y})
			}
		}
	}
	return out
}

// Eve's first corner is part-way along Ann's side, so it is not stored. When
// the entry is read again, another corner comes first. Carl's corner is 2 cm
// from one of hers if a degree is measured at the one, and a little less if it
// is measured at the other.
func TestAFirstCornerThatIsDropped(t *testing.T) {
	t.Parallel()
	for _, lat := range []int64{-84e9, -45e9, 20e9, 45e9, 84e9} {
		for _, long := range []float64{30, 100, 1000, 20000} {
			east, north := perUnit(lat)
			at := func(x, y float64) grid {
				return grid{10e9 + int64(math.Round(x/east)), lat + int64(math.Round(y/north))}
			}
			steps, tried := tuned(lat, 1e-9*long*100), 0
			for i := 0; i < len(steps); i += 1 + len(steps)/6 {
				d := steps[i]
				r := startReopened(t)
				_, err := r.Register("ann", "Ann", "D", must(shapeOf(at(-50, 0), at(0, 0), at(0, long), at(-50, long))))
				if !r.after(t, err) {
					t.Fatal(err)
				}
				low, high, end := at(0, .1*long), at(0, .9*long), at(0, .99*long)
				c := grid{at(30, 0).x, low.y}
				k := grid{c.x + d.x, c.y - d.y}
				_, err = r.Register("carl", "Carl", "D", must(shapeOf(k, grid{k.x, k.y - 90000}, grid{k.x + 2000000, k.y - 90000}, grid{k.x + 2000000, k.y})))
				if !r.after(t, err) {
					t.Fatal(err)
				}
				_, err = r.Register("eve", "Eve", "D", must(shapeOf(high, low, c, grid{c.x, end.y}, end)))
				if r.after(t, err) {
					tried++
				}
				r.finish(t)
				r.Close()
			}
			if tried == 0 {
				t.Errorf("latitude %d, %v m: no request was accepted", lat/1e9, long)
			}
		}
	}
}

// Whatever is accepted must open again: random requests, with corner counts at
// the limits, first corners that are dropped, corners at exactly the tolerance,
// all latitudes and both sides of 180 degrees.
func TestEveryAcceptedRequestReopens(t *testing.T) {
	var mu sync.Mutex
	total, large, no := map[Op]int{}, map[Op]int{}, 0
	t.Run("worlds", func(t *testing.T) {
		for seed := range uint64(240) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				r, many := randomWorld(t, seed)
				mu.Lock()
				defer mu.Unlock()
				for op, n := range r.done {
					total[op] += n
					if many {
						large[op] += n
					}
				}
				no += r.no
			})
		}
	})
	t.Logf("accepted %v, of these %v with corners near the limits; refused %d", total, large, no)
	if total[OpRegister] < 500 || total[OpSubdivide] < 500 || total[OpMerge] < 200 || large[OpSubdivide] == 0 || large[OpMerge] == 0 {
		t.Error("the test did too little")
	}
}

// randomWorld sends random requests to a new register. It also reports whether
// the parcels have about as many corners as they may have.
func randomWorld(t *testing.T, seed uint64) (*reopened, bool) {
	random := rand.New(rand.NewPCG(seed, 2026))
	pick := func(v ...float64) float64 { return v[random.IntN(len(v))] }
	lat := int64(pick(-84.6, -62, -45, 0, 33, 71, 84.6) * 1e9)
	x0 := int64(pick(10, 180, -30) * 1e9)
	east, north := perUnit(lat)
	size := pick(3, 40, 2500, 20000)
	many := 0 // corners on each straight side
	if seed%16 == 0 {
		many, size = []int{310, 332, 340, 498, 499}[seed/16%5], 400
	}
	turn := pick(0, random.Float64()*2*math.Pi)
	sin, cos := math.Sincos(turn)
	at := func(x, y float64) grid {
		x, y = x*size, y*size
		return grid{x0 + int64(math.Round((x*cos-y*sin)/east)), lat + int64(math.Round((x*sin+y*cos)/north))}
	}
	steps := tuned(lat, 1e-9*size)
	r := startReopened(t)
	// stored returns the corner that a parcel has near c, if there is one.
	stored := func(c grid) grid {
		for _, p := range r.Active() {
			for _, v := range p.Shape.Rings()[0] {
				q := grid{int64(math.Round(v[0] * 1e9)), int64(math.Round(v[1] * 1e9))}
				if q.x < c.x-180e9 {
					q.x += 360e9
				}
				if math.Hypot(float64(q.x-c.x)*east, float64(q.y-c.y)*north) < .06 {
					return q
				}
			}
		}
		return c
	}
	// off goes from there by nothing, by a little, or by exactly 2 cm.
	off := func(c grid) grid {
		c = stored(c)
		var d grid
		n := random.IntN(4)
		if many > 0 {
			n = 3 * random.IntN(2)
		}
		switch n {
		case 0:
			d = grid{random.Int64N(100), random.Int64N(100)}
		case 1, 2:
			d = steps[random.IntN(len(steps))]
			if random.IntN(3) == 0 {
				d.x += random.Int64N(3) - 1
			}
		}
		return grid{c.x + d.x*(1-2*random.Int64N(2)), c.y + d.y*(1-2*random.Int64N(2))}
	}
	// side puts corners between two others, some of them off the line.
	side := func(a, b grid, n int) (out []grid) {
		for k := 1; k <= n; k++ {
			c := grid{a.x + (b.x-a.x)*int64(k)/int64(n+1), a.y + (b.y-a.y)*int64(k)/int64(n+1)}
			if n < 5 {
				c = off(c)
			}
			out = append(out, c)
		}
		return out
	}
	// around starts the ring at any corner, also at one that will be dropped.
	around := func(n int, corners ...grid) (geo.Polygon, error) {
		var ring []grid
		for i, c := range corners {
			ring = append(append(ring, c), side(c, corners[(i+1)%len(corners)], n)...)
		}
		k := random.IntN(len(ring))
		if n > 0 && k%(n+1) == 0 && random.IntN(2) == 0 {
			k++
		}
		return shapeOf(append(slices.Clone(ring[k:]), ring[:k]...)...)
	}
	owner := func() string {
		if many > 0 || random.IntN(2) == 0 {
			return "Ann"
		}
		return "Bob"
	}
	send := func(s geo.Polygon, err error) {
		if err == nil {
			_, err = r.Register("ann", owner(), "D", s)
			r.after(t, err)
		}
	}
	register := func(n int, corners ...grid) {
		for i := range corners {
			corners[i] = off(corners[i])
		}
		send(around(n, corners...))
	}
	few := func() int { return max(many, random.IntN(3)) }
	register(few(), at(-1, 0), at(0, 0), at(0, 1), at(-1, 1))
	register(few(), at(.5, -.4), at(.9, -.4), at(.9, .1), at(.5, .1))
	if many == 0 && random.IntN(2) == 0 {
		// The first corner is on a side of the first parcel, and the third corner
		// is 2 cm from a corner of the second parcel.
		c, d := stored(at(.5, .1)), steps[random.IntN(len(steps))]
		c.x += d.x * int64(math.Copysign(1, -cos-sin))
		c.y += d.y * int64(math.Copysign(1, cos-sin))
		send(shapeOf(at(0, .15+.7*random.Float64()), at(0, .1), c, at(.5, .99), at(0, .9)))
	} else {
		register(few(), at(0, .1), at(.5, .1), at(.5, .99), at(0, .9))
	}
	rounds := 2
	if many > 0 && seed/16%2 == 0 {
		_, err := r.Merge("ann", []string{"P-0001", "P-0003"}, "D")
		r.after(t, err)
	} else if many == 0 {
		rounds = 25
		register(few(), at(-1, 1), at(-.3, 1), at(-.3, 1.7), at(-1, 1.7))
		register(few(), at(-.3, 1), at(0, 1), at(.5, .99), at(.4, 2), at(-.3, 1.7))
	}
	for round := range rounds {
		active := r.Active()
		if len(active) == 0 {
			break
		}
		p := active[random.IntN(len(active))]
		switch k := random.IntN(10); {
		case k < 5 || many > 0 && round == 0:
			ring := p.Shape.Rings()[0][1:]
			var parts []geo.Polygon
			if len(p.Shape.Rings()) == 1 && x0 != 180e9 { // cut works in plain degrees
				parts = cut(random, ring)
			}
			if many > 0 { // two parts with few corners, which take over many
				u, v := at(-.45, 0), at(-.45, 1)
				one, err1 := shapeOf(at(-1, 0), u, v, at(-1, 1))
				two, err2 := shapeOf(u, at(0, 0), at(0, 1), v)
				if err1 != nil || err2 != nil {
					t.Fatal(err1, err2)
				}
				p.ID, parts = "P-0001", []geo.Polygon{one, two}
			}
			if parts != nil {
				_, err := r.Subdivide("ann", p.ID, parts)
				r.after(t, err)
			}
		case k < 8:
			ids := []string{p.ID}
			for _, id := range must(r.Neighbours(p.ID)) {
				if len(ids) < 2 || random.IntN(3) == 0 {
					ids = append(ids, id)
				}
			}
			_, err := r.Merge("ann", ids, "D")
			r.after(t, err)
		default:
			tr, err := r.RequestTransfer("ann", p.ID, owner(), "D")
			if r.after(t, err) {
				_, err = r.Approve("bob", tr.ID)
				r.after(t, err)
			}
		}
	}
	r.finish(t)
	r.Close()
	return r, many > 0
}

// An entry that would not be the same after reading it is refused before it is
// written. No request is known to do this, so the test makes such an entry by
// hand: a transfer has no reason, and bad UTF-8 in one is read back differently.
func TestAnEntryThatReadsDifferentlyIsNotWritten(t *testing.T) {
	path, r := sample(t)
	good, active, head := must(os.ReadFile(path)), r.Active(), r.Head()
	e := Entry{Op: OpRequest, By: "ann", Parcels: []string{active[0].ID}, Owner: "Ash Farm", Title: "D-6", Reason: "\xff"}
	if _, err := r.commit(e); !errors.Is(err, ErrReplay) {
		t.Errorf("got %v, want ErrReplay", err)
	}
	if !bytes.Equal(must(os.ReadFile(path)), good) || r.Head() != head || !reflect.DeepEqual(r.Active(), active) {
		t.Error("the refused entry changed the register")
	}
	e.Reason = ""
	must(r.commit(e))
	must(Open(path)).Close()
}
