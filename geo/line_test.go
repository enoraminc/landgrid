package geo

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"testing"
)

// raw builds a shape from whole nano-degrees around the equator, where one is
// about 0.111 mm.
func raw(t testing.TB, corners ...point) Polygon {
	t.Helper()
	p, err := fromRings([]ring{corners})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func hasCorner(p Polygon, c point) bool {
	for _, r := range p.rings {
		for _, v := range r {
			if v == c {
				return true
			}
		}
	}
	return false
}

// The README gives 0.1 mm. One unit is 0.11 mm here, so a corner that is one
// unit beside a side is put on it.
func TestCornersArePutOnTheSide(t *testing.T) {
	const s = 1_000_000
	whole := raw(t, point{0, 0}, point{s, 0}, point{s, s}, point{0, s})
	for _, in := range []int64{0, 1, 2, 3, 100, -1, -2, -100} {
		m := point{s / 2, in}
		parts, err := Fit(whole, []Polygon{
			raw(t, point{0, 0}, m, point{s / 2, s}, point{0, s}),
			raw(t, m, point{s, 0}, point{s, s}, point{s / 2, s}),
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if want := (point{s / 2, 0}); !hasCorner(parts[0], want) || !hasCorner(parts[1], want) {
			t.Errorf("a corner %d units inside the side was not put on it", in)
		}
	}
}

// A line may be written from either end and on either side of 180 degrees.
func TestALineHasOneName(t *testing.T) {
	a, b := point{halfTurn - 500, 7}, point{halfTurn + 500, 3}
	turned := func(p point) point { return point{p.X - fullTurn, p.Y} }
	want := drawn(a, b)
	for i, got := range []line{drawn(b, a), drawn(turned(a), turned(b)), drawn(turned(b), turned(a))} {
		if got != want {
			t.Errorf("name %d: %v, want %v", i, got, want)
		}
	}
	if p, q := (point{halfTurn, 0}), (point{halfTurn, 9}); drawn(p, q) != drawn(turned(q), turned(p)) {
		t.Error("180 and -180 degrees are the same meridian")
	}
}

// Rounding to the grid must always be good enough for onLine.
func TestRoundingStaysOnTheLine(t *testing.T) {
	random := rand.New(rand.NewPCG(31, 32))
	for range 200_000 {
		y := (random.Int64N(170) - 85) * unitsPerDegree * 99 / 100
		a := point{0, y}
		b := point{random.Int64N(1e8), y + random.Int64N(2e8) - 1e8}
		l := drawn(a, b)
		f := random.Float64()
		c := point{a.X + int64(f*float64(b.X-a.X)) + random.Int64N(100) - 50, a.Y + int64(f*float64(b.Y-a.Y)) + random.Int64N(100) - 50}
		if q := l.onto(c); !l.has(q) || l.onto(q) != q {
			t.Fatalf("%v is not on %v", q, l)
		}
	}
}

// The second cut is judged by the registered side and not by the edge that the
// first one left, and merging gives the registered shape back. Longitudes cross
// 180 degrees, so the sides have to move together with the corners.
func TestCutAndMergeGivesTheShapeBack(t *testing.T) {
	random := rand.New(rand.NewPCG(21, 22))
	for i := range 500 {
		x0, j := int64(halfTurn)-500_000, func() int64 { return random.Int64N(200_000) }
		a, b := point{x0 + j(), j()}, point{x0 + 1_000_000 - j(), j()}
		c, d := point{x0 + 1_000_000 - j(), 1_000_000 - j()}, point{x0 + j(), 1_000_000 - j()}
		whole := raw(t, a, b, c, d)
		on := func(p, q point, f float64) point {
			return point{p.X + int64(f*float64(q.X-p.X)), p.Y + int64(f*float64(q.Y-p.Y)) + random.Int64N(5) - 2}
		}
		var pieces []Polygon
		rest, u, v := whole, a, d
		for _, f := range []float64{.3, .5, .7} {
			m, n := on(a, b, f), on(d, c, f)
			parts, err := Fit(rest, []Polygon{raw(t, u, m, n, v), raw(t, m, b, c, n)}, nil)
			if err != nil {
				t.Fatalf("case %d: %v", i, err)
			}
			pieces, rest = append(pieces, parts[0]), parts[1]
			u, v = m, n
		}
		pieces = append(pieces, rest)
		random.Shuffle(len(pieces), func(i, k int) { pieces[i], pieces[k] = pieces[k], pieces[i] })
		joined, err := Union(pieces)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if joined.Vertices() != 4 {
			t.Fatalf("case %d: %d corners are left, want 4", i, joined.Vertices())
		}
		for _, want := range whole.rings[0] {
			if !hasCorner(joined, want) {
				t.Fatalf("case %d: the corner %v has moved", i, want)
			}
		}
	}
}

// A cut through a hole leaves corners on it too. The last place is across the
// antimeridian, with the hole on the far side.
func TestCutAndMergeKeepsAHole(t *testing.T) {
	for _, x := range []float64{0, 179.9995, 179.9998} {
		at := func(ring ...xy) []xy {
			for i := range ring {
				if ring[i][0] += x; ring[i][0] > 180 {
					ring[i][0] -= 360
				}
			}
			return ring
		}
		whole := shape(t, at(xy{0, 0}, xy{.001, 0}, xy{.001, .001}, xy{0, .001}), at(xy{.0004, .0004}, xy{.0006, .00041}, xy{.0006, .0006}, xy{.0004, .00061}))
		left := shape(t, at(xy{0, 0}, xy{.0005, 0}, xy{.0005, .000405}, xy{.0004, .0004}, xy{.0004, .00061}, xy{.0005, .000605}, xy{.0005, .001}, xy{0, .001}))
		right := shape(t, at(xy{.0005, 0}, xy{.001, 0}, xy{.001, .001}, xy{.0005, .001}, xy{.0005, .000605}, xy{.0006, .0006}, xy{.0006, .00041}, xy{.0005, .000405}))
		parts, err := Fit(whole, []Polygon{left, right}, nil)
		if err != nil {
			t.Fatal(err)
		}
		joined, err := Union(parts)
		if err != nil {
			t.Fatalf("at %v degrees: %v", x, err)
		}
		if len(joined.rings) != 2 || joined.Vertices() != 8 {
			t.Errorf("at %v degrees: got %v", x, joined.Rings())
		}
	}
}

// The tolerance is used once, when a shape comes in. After that the older
// survey of a fence holds, and it does not move.
func TestAdjoinTakesOverTheOlderBoundary(t *testing.T) {
	const s = 1_000_000 // about 111 m
	old := raw(t, point{0, 0}, point{s, 0}, point{s, s}, point{0, s})
	in := raw(t, point{s + 150, -s / 2}, point{2 * s, -s / 2}, point{2 * s, s / 2}, point{s - 150, s / 2})
	got, err := Adjoin(in, []Polygon{old})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []point{{s, 0}, {s, s / 2}, {s + 150, -s / 2}, {2 * s, -s / 2}, {2 * s, s / 2}} {
		if !hasCorner(got, c) {
			t.Errorf("the corner %v is missing in %v", c, got.rings)
		}
	}
	joined, err := Union([]Polygon{old, got})
	if err != nil {
		t.Fatal(err)
	}
	if joined.Vertices() != 8 {
		t.Errorf("the joined shape has %d corners, want 8", joined.Vertices())
	}
	if again, err := Adjoin(got, []Polygon{old}); err != nil || !reflect.DeepEqual(again, got) {
		t.Errorf("lining up twice gives something else: %v", err)
	}
}

// A cut on the other side of a fence does not put a corner on this side. The new
// shape may therefore end 5 cm from it.
func TestACutLeavesNoCornerOnTheNeighbour(t *testing.T) {
	const s = 1_000_000
	parts, err := Fit(raw(t, point{0, 0}, point{s, 0}, point{s, s}, point{0, s}), []Polygon{
		raw(t, point{0, 0}, point{s, 0}, point{s, s / 2}, point{0, s / 2}),
		raw(t, point{0, s / 2}, point{s, s / 2}, point{s, s}, point{0, s}),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	in := raw(t, point{s, 0}, point{2 * s, 0}, point{2 * s, s/2 + 450}, point{s, s/2 + 450})
	got, err := Adjoin(in, parts)
	if err != nil || got.Vertices() != 4 {
		t.Errorf("got %v, %v", got.rings, err)
	}
}

// Both ends of a side are pulled one way by 1.8 cm, and a corner half-way is
// 1.8 cm further. Each step alone is allowed, but together they are not.
func TestAdjoinMovesABoundaryOnlyOnce(t *testing.T) {
	const s = 1_000_000
	const d = 162 // 1.8 cm
	left := raw(t, point{0, -s}, point{s / 4, -s}, point{s / 4, -d}, point{0, -d})
	right := raw(t, point{3 * s / 4, -s}, point{s, -s}, point{s, -d}, point{3 * s / 4, -d})
	middle := raw(t, point{s / 2, -2 * d}, point{s/2 - s/10, -s}, point{s/2 + s/10, -s})
	in := raw(t, point{0, 0}, point{s, 0}, point{s, s}, point{0, s})
	if _, err := Adjoin(in, []Polygon{left, right}); err != nil {
		t.Errorf("1.8 cm once: %v", err)
	}
	if _, err := Adjoin(in, []Polygon{left, right, middle}); !errors.Is(err, ErrInvalid) {
		t.Errorf("1.8 cm twice: got %v, want ErrInvalid", err)
	}
}

// An edge may take over an older line only if both of its ends are on it.
func TestAnEdgeKeepsToItsLine(t *testing.T) {
	const s = 1_000_000
	old := wall{point{0, 0}, point{s, 0}, drawn(point{0, 0}, point{s, 0}), scaleAt(0)}
	f := fitter{walls: []wall{old}}
	for _, tc := range []struct {
		a, b point
		same bool
	}{
		{point{0, 0}, point{s / 2, 0}, true},
		{point{s / 2, 0}, point{s / 4, 0}, true},
		{point{0, 0}, point{s / 2, 1}, false}, // 0.11 mm beside it
		{point{0, -1}, point{s / 2, 0}, false},
		{point{s / 2, 0}, point{s + 200, 0}, false}, // past its end
	} {
		if got := f.lineAt(tc.a, tc.b) == old.on; got != tc.same {
			t.Errorf("from %v to %v: on the older line = %v, want %v", tc.a, tc.b, got, tc.same)
		}
	}
}

// Two shapes that only look alike are not on the same lines.
func TestUnionNeedsTheSameLines(t *testing.T) {
	const s = 1_000_000
	a := raw(t, point{0, 0}, point{s, 0}, point{s, s}, point{0, s})
	b := raw(t, point{s + 9, 0}, point{2 * s, 0}, point{2 * s, s}, point{s + 9, s})
	if _, err := Union([]Polygon{a, b}); !errors.Is(err, ErrNotOnePiece) {
		t.Errorf("got %v, want ErrNotOnePiece", err)
	}
}

func TestRelateLinedUpAllowsOnlyRounding(t *testing.T) {
	const s = 1_000_000
	a := raw(t, point{0, 0}, point{s, 0}, point{s, s}, point{0, s})
	for in, want := range map[int64]bool{0: false, 2: false, 4: true, 90: true} {
		b := raw(t, point{s - in, 0}, point{2 * s, 0}, point{2 * s, s}, point{s - in, s})
		if got := RelateLinedUp(a, b) == Overlap; got != want {
			t.Errorf("%d units: got %v", in, got)
		}
		if Relate(a, b) != Side {
			t.Errorf("%d units: Relate must allow it", in)
		}
	}
}
