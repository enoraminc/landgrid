package registry

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/enoraminc/landgrid/geo"
)

// metres builds a shape from corners in metres, turned by an angle. Decimals
// is how finely its coordinates are written down; 9 is the finest.
func metres(t testing.TB, angle float64, decimals int, corners ...[2]float64) geo.Polygon {
	t.Helper()
	unit := math.Pow10(decimals)
	sin, cos := math.Sincos(angle)
	ring := make([][2]float64, 0, len(corners)+1)
	for _, c := range corners {
		x, y := c[0]*cos-c[1]*sin, c[0]*sin+c[1]*cos
		ring = append(ring, [2]float64{
			math.Round((-30+x/78846.8)*unit) / unit,
			math.Round((45+y/111131.8)*unit) / unit,
		})
	}
	p, err := geo.New([][][2]float64{append(ring, ring[0])})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func rect(t testing.TB, x0, y0, x1, y1 float64) geo.Polygon {
	t.Helper()
	return metres(t, 0, 9, [2]float64{x0, y0}, [2]float64{x1, y0}, [2]float64{x1, y1}, [2]float64{x0, y1})
}

// checkApart compares every pair of active parcels.
func checkApart(t *testing.T, r *Registry) {
	t.Helper()
	active := r.Active()
	for i, p := range active {
		for _, q := range active[:i] {
			if geo.RelateLinedUp(p.Shape, q.Shape) == geo.Overlap {
				t.Fatalf("after %d changes %s and %s claim the same ground", len(r.Journal()), p.ID, q.ID)
			}
		}
	}
}

func areas(r *Registry) map[string]float64 {
	sum := map[string]float64{}
	for _, p := range r.Active() {
		sum[p.Owner] += p.AreaSqM
	}
	return sum
}

// file is the journal as it would be on disk.
func file(entries []Entry) []byte {
	var out bytes.Buffer
	for _, e := range entries {
		out.Write(must(json.Marshal(e)))
		out.WriteByte('\n')
	}
	return out.Bytes()
}

// Each subdivision here puts the outer edge almost 2 cm away from where it
// was, which one survey may do, and a merge then builds on the result. Doing
// it 300 times must not move the boundary.
func TestRepeatedChangesDoNotMoveABoundary(t *testing.T) {
	for name, tc := range map[string]struct {
		step      float64
		neighbour bool
	}{
		"into a neighbour":      {.019, true},
		"into unclaimed ground": {.019, false},
		"giving ground away":    {-.019, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := New()
			a := must(r.Register("eve", "Eve", "D-1", rect(t, 0, 0, 110, 110)))
			if tc.neighbour {
				must(r.Register("bob", "Bob", "D-2", rect(t, 110, 0, 220, 110)))
			}
			id, before, edge := a.ID, a.AreaSqM, 110.0
			for range 300 {
				edge += tc.step
				parts, err := r.Subdivide("eve", id, []geo.Polygon{rect(t, 0, 0, 50, 110), rect(t, 50, 0, edge, 110)})
				if err != nil {
					// The boundary stayed where it was, so the request is now
					// too far off. Start again from the real boundary.
					edge = 110 + tc.step
					parts = must(r.Subdivide("eve", id, []geo.Polygon{rect(t, 0, 0, 50, 110), rect(t, 50, 0, edge, 110)}))
				}
				checkApart(t, r)
				m := must(r.Merge("eve", []string{parts[0].ID, parts[1].ID}, "D-1"))
				checkApart(t, r)
				id = m.ID
			}
			if d := must(r.Parcel(id)).AreaSqM - before; math.Abs(d) > .02 {
				t.Errorf("the parcel changed by %.2f m²", d)
			}
			must(Read(bytes.NewReader(file(r.Journal()))))
		})
	}
}

// The parts are within the tolerance of the parcel that they divide, but not
// of the neighbour, who is already almost as close as a survey may be.
func TestSubdivideKeepsOffTheNeighbour(t *testing.T) {
	r := New()
	a := must(r.Register("eve", "Eve", "D-1", rect(t, 0, 0, 110, 110)))
	must(r.Register("bob", "Bob", "D-2", rect(t, 109.985, 0, 220, 110)))
	must(r.Subdivide("eve", a.ID, []geo.Polygon{rect(t, 0, 0, 50, 110), rect(t, 50, 0, 110.015, 110)}))
	checkApart(t, r)
}

// The second plot is lined up with the first, which moves its side by 1.9 cm at
// one end. A third survey is judged by the side as it is stored. If it were
// judged by the side as it was sent, a merge of the first two would overlap it.
func TestTheStoredSideIsTheOneThatCounts(t *testing.T) {
	r := New()
	a := must(r.Register("eve", "Eve", "D-1", rect(t, 0, 0, 10, 10)))
	b := must(r.Register("eve", "Eve", "D-2", rect(t, 10.019, 0, 20, 20)))
	if _, err := r.Register("bob", "Bob", "D-3", rect(t, 0, 10, 10.034, 20)); !errors.Is(err, ErrOverlap) {
		t.Errorf("3.4 cm into the stored side: got %v, want ErrOverlap", err)
	}
	must(r.Register("bob", "Bob", "D-3", rect(t, 0, 10, 10.015, 20)))
	must(r.Merge("eve", []string{a.ID, b.ID}, "D-4"))
	checkApart(t, r)
}

// A journal written by hand, with correct hashes, whose parts reach further
// than a live request could store.
func TestReplayRefusesDrift(t *testing.T) {
	r := New()
	a := must(r.Register("eve", "Eve", "D-1", rect(t, 0, 0, 110, 110)))
	must(r.Subdivide("eve", a.ID, []geo.Polygon{rect(t, 0, 0, 50, 110), rect(t, 50, 0, 110, 110)}))
	entries := r.Journal()
	must(Read(bytes.NewReader(file(entries))))
	entries[1].Shapes[1] = rect(t, 50, 0, 110.019, 110)
	if err := entries[1].seal(); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(bytes.NewReader(file(entries))); !errors.Is(err, ErrJournal) {
		t.Errorf("got %v, want ErrJournal", err)
	}
}

// Random subdivisions and merges by two owners, with survey errors in every
// corner. Nothing may overlap, and each owner must keep the same ground.
func TestRandomChangesKeepTheGround(t *testing.T) {
	random := rand.New(rand.NewPCG(7, 8))
	done := map[Op]int{}
	for round := range 12 {
		angle := random.Float64() * 2 * math.Pi
		r := New()
		for i := range 4 {
			x, y := float64(i%2)*40, float64(i/2)*40
			must(r.Register("ann", []string{"Ann", "Bob"}[i%2], "D", metres(t, angle, 9,
				[2]float64{x, y}, [2]float64{x + 40, y}, [2]float64{x + 40, y + 40}, [2]float64{x, y + 40})))
		}
		start := areas(r)
		for range 150 {
			active := r.Active()
			p := active[random.IntN(len(active))]
			if random.IntN(2) == 0 {
				if rings := p.Shape.Rings(); len(rings) == 1 {
					if _, err := r.Subdivide("ann", p.ID, cut(random, rings[0][1:])); err == nil {
						done[OpSubdivide]++
					}
				}
			} else {
				for _, id := range must(r.Neighbours(p.ID)) {
					if must(r.Parcel(id)).Owner != p.Owner {
						continue
					}
					if _, err := r.Merge("ann", []string{p.ID, id}, "D"); err == nil {
						done[OpMerge]++
						break
					}
				}
			}
			checkApart(t, r)
		}
		for owner, area := range areas(r) {
			if d := area - start[owner]; math.Abs(d) > .05 {
				t.Errorf("round %d: the ground of %s changed by %.3f m²", round, owner, d)
			}
		}
		must(Read(bytes.NewReader(file(r.Journal()))))
	}
	if done[OpSubdivide] < 200 || done[OpMerge] < 200 {
		t.Errorf("the test did too little: %v", done)
	}
}

// cut divides a ring along a line between two of its sides and then moves
// every corner of both parts by up to about 1 cm.
func cut(random *rand.Rand, ring [][2]float64) []geo.Polygon {
	n := len(ring)
	i, k := random.IntN(n), random.IntN(n-1)
	if k >= i {
		k++
	}
	i, k = min(i, k), max(i, k)
	on := func(i int) [2]float64 {
		a, b, f := ring[i], ring[(i+1)%n], .1+.8*random.Float64()
		return [2]float64{a[0] + f*(b[0]-a[0]), a[1] + f*(b[1]-a[1])}
	}
	u, v := on(i), on(k)
	one := append([][2]float64{u}, ring[i+1:k+1]...)
	one = append(one, v)
	two := append([][2]float64{v}, ring[k+1:]...)
	two = append(append(two, ring[:i+1]...), u)
	var out []geo.Polygon
	for _, part := range [][][2]float64{one, two} {
		var moved [][2]float64
		for _, c := range part {
			moved = append(moved, [2]float64{c[0] + (random.Float64()-.5)*1.6e-7, c[1] + (random.Float64()-.5)*1.2e-7})
		}
		p, err := geo.New([][][2]float64{append(moved, moved[0])})
		if err != nil {
			return nil
		}
		out = append(out, p)
	}
	return out
}

// Honest requests with 7 decimals must still go through, at any angle, with
// neighbours on every side.
func TestOrdinarySubdivisionsAreAccepted(t *testing.T) {
	for deg := 0; deg < 360; deg += 5 {
		angle := float64(deg) * math.Pi / 180
		box := func(x0, y0, x1, y1 float64) geo.Polygon {
			return metres(t, angle, 7, [2]float64{x0, y0}, [2]float64{x1, y0}, [2]float64{x1, y1}, [2]float64{x0, y1})
		}
		r := New()
		for i := range 9 {
			x, y := float64(i%3)*30, float64(i/3)*20
			must(r.Register("ann", "Ann", "D", box(x, y, x+30, y+20)))
		}
		for i, p := range r.Active() {
			x, y, m := float64(i%3)*30, float64(i/3)*20, 7+float64(i)*1.7
			if _, err := r.Subdivide("ann", p.ID, []geo.Polygon{box(x, y, x+m, y+20), box(x+m, y, x+30, y+20)}); err != nil {
				t.Errorf("%d degrees, plot %d: %v", deg, i, err)
			}
		}
		checkApart(t, r)
	}
}
