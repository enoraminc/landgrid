package geo

import (
	"errors"
	"math"
	"math/rand/v2"
	"reflect"
	"testing"
)

// The tolerance is a promise in the README, so changing it must be noticed.
func TestToleranceIsTwoCentimetres(t *testing.T) {
	const side = .001
	base := shape(t, box(0, 0, side, side))
	for _, lat := range []bool{false, true} {
		for _, tc := range []struct {
			cm       float64
			relation Relation
			gap      Relation
			tiles    bool
		}{{1.5, Side, Side, true}, {1.9, Side, Side, true}, {2.1, Overlap, Apart, false}, {3, Overlap, Apart, false}} {
			metre := 1 / 111_319.49 // degrees of longitude at the equator
			if lat {
				metre = 1 / 110_574.0
			}
			d := tc.cm / 100 * metre
			at := func(from, to float64) Polygon {
				if lat {
					return shape(t, box(0, from, side, to-from))
				}
				return shape(t, box(from, 0, to-from, side))
			}
			if got := Relate(base, at(side-d, 2*side)); got != tc.relation {
				t.Errorf("%v cm over: got %v, want %v", tc.cm, got, tc.relation)
			}
			if got := Relate(base, at(side+d, 2*side)); got != tc.gap {
				t.Errorf("%v cm short: got %v, want %v", tc.cm, got, tc.gap)
			}
			if err := CheckTiling(base, []Polygon{at(0, side/2), at(side/2+d, side)}); (err == nil) != tc.tiles {
				t.Errorf("a gap of %v cm: got %v", tc.cm, err)
			}
			if err := CheckTiling(base, []Polygon{at(0, side/2), at(side/2, side+d)}); (err == nil) != tc.tiles {
				t.Errorf("%v cm outside: got %v", tc.cm, err)
			}
		}
	}
}

// Near the tolerance, snapping depends on which shape comes first. The answer
// must not.
func TestRelateIsTheSameBothWays(t *testing.T) {
	random := rand.New(rand.NewPCG(11, 12))
	cm := 1 / 111_319.49 / 100
	noise := func() float64 { return (random.Float64() - .5) * 6 * cm }
	for range 60_000 {
		var a, b []xy
		for i := range 4 { // a shared zigzag, surveyed twice
			x, y := float64(i%2)*30*cm*random.Float64(), float64(i)*100*cm
			a, b = append(a, xy{x + noise(), y + noise()}), append(b, xy{x + noise(), y + noise()})
		}
		a = append(a, xy{-500 * cm, 300 * cm}, xy{-500 * cm, 0})
		b = append(b, xy{500 * cm, 300 * cm}, xy{500 * cm, 0})
		p, q := shape(t, a), shape(t, b)
		if one, two := Relate(p, q), Relate(q, p); one != two {
			t.Fatalf("Relate = %v one way and %v the other\n%v\n%v", one, two, p.Rings(), q.Rings())
		}
	}
}

// reachesOut reports whether a corner of a part is outside the whole by more
// than the 0.1 mm that the README gives.
func reachesOut(whole Polygon, parts []Polygon) bool {
	for _, p := range parts {
		for _, r := range p.rings {
			for _, c := range r {
				c.X = nearest(c.X, whole.rings[0][0].X)
				off := math.Inf(1)
				for _, w := range whole.rings {
					for k := range w {
						a, b := w.edge(k)
						off = min(off, scaleAt(c.Y).distance(c, a, b))
					}
				}
				if locate(c, c, whole.rings) == outside && off > .0001 {
					return true
				}
			}
		}
	}
	return false
}

func TestFitKeepsTheBoundary(t *testing.T) {
	random := rand.New(rand.NewPCG(13, 14))
	for i := range 2000 {
		// A slanted four-sided parcel, sometimes across the antimeridian,
		// cut by a line between two opposite sides. Every corner of the
		// parts then moves by up to about 1 cm.
		x0, y0 := -30.0, float64(random.IntN(160)-80)
		if i%4 == 0 {
			x0 = 180 - .0002
		}
		wrap := func(p xy) xy {
			if p[0] > 180 {
				p[0] -= 360
			}
			return p
		}
		j := func() float64 { return random.Float64() * .0003 }
		c := []xy{{x0 + j(), y0 + j()}, {x0 + .001 - j(), y0 + j()}, {x0 + .001 - j(), y0 + .001 - j()}, {x0 + j(), y0 + .001 - j()}}
		on := func(a, b xy) xy {
			f := .2 + .6*random.Float64()
			return xy{a[0] + f*(b[0]-a[0]), a[1] + f*(b[1]-a[1])}
		}
		u, v := on(c[0], c[1]), on(c[2], c[3])
		moved := func(pts ...xy) Polygon {
			out := make([]xy, len(pts))
			for i, p := range pts {
				out[i] = wrap(xy{p[0] + (random.Float64()-.5)*1.6e-7, p[1] + (random.Float64()-.5)*1.6e-7})
			}
			return shape(t, out)
		}
		whole := shape(t, []xy{wrap(c[0]), wrap(c[1]), wrap(c[2]), wrap(c[3])})
		parts, err := Fit(whole, []Polygon{moved(c[0], u, v, c[3]), moved(u, c[1], c[2], v)}, nil)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if reachesOut(whole, parts) {
			t.Fatalf("case %d: a part reaches outside the whole", i)
		}
		if d := parts[0].AreaSqM() + parts[1].AreaSqM() - whole.AreaSqM(); math.Abs(d) > .03 {
			t.Fatalf("case %d: %.4f m² appeared or vanished", i, d)
		}
		again, err := Fit(whole, parts, nil)
		if err != nil || !reflect.DeepEqual(again, parts) {
			t.Fatalf("case %d: fitting twice gives something else: %v", i, err)
		}
	}
}

func TestFitGivesPartsTheSameInnerBoundary(t *testing.T) {
	cm := 1 / 111_319.49 / 100
	whole := shape(t, box(0, 0, .001, .001), box(.0004, .0004, .0002, .0002))
	left := []xy{{0, 0}, {.0005, 0}, {.0005, .0004}, {.0004, .0004}, {.0004, .0006}, {.0005, .0006}, {.0005, .001}, {0, .001}}
	right := []xy{{.0005 + cm, 0}, {.001, 0}, {.001, .001}, {.0005 + cm, .001}, {.0005 + cm, .0006}, {.0006, .0006}, {.0006, .0004}, {.0005 + cm, .0004}}
	parts, err := Fit(whole, []Polygon{shape(t, left), shape(t, right)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reachesOut(whole, parts) {
		t.Error("a part reaches into the hole or outside")
	}
	shared := 0
	in := edgeSet(parts[1].rings)
	for e := range edgeSet(parts[0].rings) {
		if in[e.reversed()] {
			shared++
		}
	}
	if shared != 2 {
		t.Errorf("the parts share %d edges exactly, want 2", shared)
	}
}

func TestFitRefuses(t *testing.T) {
	whole := shape(t, box(0, 0, .002, .001))
	left := shape(t, box(0, 0, .001, .001))
	if _, err := Fit(whole, []Polygon{left}, nil); !errors.Is(err, ErrGap) {
		t.Errorf("half of it: got %v", err)
	}
	if _, err := Fit(whole, nil, nil); !errors.Is(err, ErrGap) {
		t.Errorf("no parts: got %v", err)
	}
	// Two feet 5 cm apart on a line between parts would leave a side of 5 cm.
	near := shape(t, []xy{{.001, 0}, {.002, 0}, {.002, .0005}, {.001, .0005}})
	top := shape(t, []xy{{.001, .0005}, {.002, .0005}, {.002, .001}, {.001, .001}})
	low := shape(t, box(0, 0, .001, .0005+5e-7))
	high := shape(t, box(0, .0005+5e-7, .001, .0005-5e-7))
	if _, err := Fit(whole, []Polygon{near, top, low, high}, nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("a side of 5 cm: got %v", err)
	}
}

func TestTooManyCornersInOneOperation(t *testing.T) {
	ring := func(x float64) Polygon {
		pts := make([]xy, MaxVertices)
		for i := range pts {
			sin, cos := math.Sincos(2 * math.Pi * float64(i) / MaxVertices)
			pts[i] = xy{x + cos*.1, sin * .1}
		}
		return shape(t, pts)
	}
	polys := []Polygon{ring(0), ring(1), shape(t, box(2, 0, .001, .001))}
	if _, err := Union(polys); !errors.Is(err, ErrInvalid) {
		t.Errorf("Union: got %v", err)
	}
	if err := CheckTiling(polys[0], polys[1:]); !errors.Is(err, ErrInvalid) {
		t.Errorf("CheckTiling: got %v", err)
	}
}

// Both parts are small enough, but not together with the parcel.
func TestFitCountsAllCorners(t *testing.T) {
	round := func(n int) (r []xy) {
		for i := range n {
			sin, cos := math.Sincos(2 * math.Pi * float64(i) / float64(n))
			r = append(r, xy{cos * .1, sin * .1})
		}
		return r
	}
	for n, ok := range map[int]bool{600: true, MaxVertices: false} {
		r := round(n)
		half := n / 2
		parts := []Polygon{shape(t, r[:half+1]), shape(t, append(append([]xy{}, r[half:]...), r[0]))}
		if _, err := Fit(shape(t, r), parts, nil); (err == nil) != ok {
			t.Errorf("%d corners: got %v", n, err)
		}
	}
}

// Lining up can add corners, and the limit holds for the result.
func TestAdjoinCountsTheNewCorners(t *testing.T) {
	const m = 9000 // about 1 m
	fence := []point{{0, -1000 * m}, {1000 * m, -1000 * m}}
	for i := 10; i >= 0; i-- { // a fence that is not quite straight
		fence = append(fence, point{int64(i) * 100 * m, int64(i%2) * 60})
	}
	old := raw(t, fence...)
	for extra, ok := range map[int]bool{100: true, MaxVertices - 4: false} {
		in := []point{{0, 0}, {1000 * m, 0}, {1000 * m, 1000 * m}}
		for i := range extra {
			in = append(in, point{1000*m - int64(i+1)*m*999/int64(extra+1), 1000*m + int64((i+1)%2)*m*8})
		}
		if _, err := Adjoin(raw(t, append(in, point{0, 1000 * m})...), []Polygon{old}); (err == nil) != ok {
			t.Errorf("%d corners: got %v", extra+4, err)
		}
	}
}

// Reading the journal lines a stored shape up again, and that must not change
// it. Here the first corner is dropped and other corners are 2 cm away, give or
// take less than the length of a degree differs from one end of the shape to
// the other.
func TestLiningUpAgainChangesNothing(t *testing.T) {
	random := rand.New(rand.NewPCG(21, 22))
	fitted := 0
	for i := range 6000 {
		lat := []int64{-84e9, -45e9, 3e9, 60e9, 84e9}[i%5]
		s := scaleAt(lat)
		at := func(x, y float64) point { return point{int64(math.Round(x / s.x)), lat + int64(math.Round(y/s.y))} }
		long := []float64{10, 1000, 30000}[random.IntN(3)]
		away := func(p point) point { // 2 cm away, in any direction
			sin, cos := math.Sincos(random.Float64() * 2 * math.Pi)
			d := point{int64(math.Round(cos * Tolerance / s.x)), int64(math.Round(sin * Tolerance / s.y))}
			q := d
			for n := 0; n < 200 && math.Abs(s.distance(q, point{}, point{})-Tolerance) > 3e-5*Tolerance; n++ {
				q = point{d.X + random.Int64N(9) - 4, d.Y + random.Int64N(9) - 4}
			}
			return point{p.X + q.X, p.Y + q.Y}
		}
		c := at(20, .1*long)
		k := away(c)
		olds := []Polygon{
			raw(t, at(-20, 0), at(0, 0), at(0, long), at(-20, long)),
			raw(t, k, point{k.X, k.Y - 90000}, point{k.X + 2_000_000, k.Y - 90000}, point{k.X + 2_000_000, k.Y}),
		}
		first := at(0, (.2+.7*random.Float64())*long)
		one, err := Adjoin(raw(t, first, away(at(0, .1*long)), c, at(20, .99*long), away(at(0, .99*long))), olds)
		if err != nil {
			continue
		}
		fitted++
		if again, err := Adjoin(raw(t, one.rings[0]...), olds); err != nil || !reflect.DeepEqual(again, one) {
			t.Fatalf("case %d: lining up again gives something else: %v\n%v\n%v", i, err, one.rings, again.rings)
		}
	}
	if fitted < 1000 {
		t.Errorf("only %d shapes were fitted", fitted)
	}
}
