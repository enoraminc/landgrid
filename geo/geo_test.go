package geo

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"
)

type xy = [2]float64

func shape(t testing.TB, rings ...[]xy) Polygon {
	t.Helper()
	p, err := New(closed(rings))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func closed(rings [][]xy) [][][2]float64 {
	out := make([][][2]float64, len(rings))
	for i, r := range rings {
		out[i] = append(append([]xy{}, r...), r[0])
	}
	return out
}

func box(x, y, w, h float64) []xy {
	return []xy{{x, y}, {x + w, y}, {x + w, y + h}, {x, y + h}}
}

func TestNewRefusesBadShapes(t *testing.T) {
	cm := 1e-7 // about 1 cm in degrees
	for name, rings := range map[string][][]xy{
		"not a number":            {{{0, 0}, {.001, 0}, {math.NaN(), .001}}},
		"infinite":                {{{0, 0}, {.001, 0}, {math.Inf(1), .001}}},
		"metres, not degrees":     {box(500000, 4649776, 100, 100)},
		"bowtie":                  {{{0, 0}, {.001, .001}, {.001, 0}, {0, .001}}},
		"spike":                   {{{0, 0}, {.001, 0}, {.002, 0}, {.001, 0}, {.001, .001}, {0, .001}}},
		"touches itself at point": {{{0, 0}, {.001, .001}, {.002, 0}, {.002, .002}, {.001, .001}, {0, .002}}},
		"all on one line":         {{{0, 0}, {.001, .001}, {.002, .002}}},
		"sliver 5 cm wide":        {box(0, 0, .001, 5*cm)},
		"doubled corner":          {{{0, 0}, {.001, 0}, {.001, 0}, {.001, .001}, {0, .001}}},
		"wider than a degree":     {box(0, 0, 1.1, .5)},
		"round a pole":            {{{0, 84}, {120, 84}, {-120, 84}}},
		"near a pole":             {box(0, 89, .001, .001)},
		"hole outside":            {box(0, 0, .001, .001), box(.01, .01, .0005, .0005)},
		"hole in the notch":       {{{0, 0}, {.003, 0}, {.003, .003}, {.002, .003}, {.002, .001}, {.001, .001}, {.001, .003}, {0, .003}}, box(.0012, .0015, .0005, .0005)},
		"hole across the edge":    {box(0, 0, .001, .001), box(.0005, .0005, .001, .0001)},
		"hole on the edge":        {box(0, 0, .001, .001), box(0, .0002, .0005, .0005)},
		"same hole twice":         {box(0, 0, .001, .001), box(.0002, .0002, .0002, .0002), box(.0002, .0002, .0002, .0002)},
		"hole in a hole":          {box(0, 0, .001, .001), box(.0002, .0002, .0006, .0006), box(.0004, .0004, .0002, .0002)},
	} {
		if _, err := New(closed(rings)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
	if _, err := New([][][2]float64{box(0, 0, 1, 1)}); !errors.Is(err, ErrInvalid) {
		t.Error("an open ring was accepted")
	}
	if _, err := New(nil); !errors.Is(err, ErrInvalid) {
		t.Error("no rings was accepted")
	}
	big := make([]xy, MaxVertices+1)
	for i := range big {
		sin, cos := math.Sincos(2 * math.Pi * float64(i) / float64(len(big)))
		big[i] = xy{cos * .1, sin * .1}
	}
	if _, err := New(closed([][]xy{big})); !errors.Is(err, ErrInvalid) {
		t.Error("too many corners were accepted")
	}
	shape(t, big[:MaxVertices])
}

func TestTurnMatchesBigIntegers(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	b := func(v int64) *big.Int { return big.NewInt(v) }
	product := func(p, q, r, s int64) *big.Int {
		return new(big.Int).Mul(new(big.Int).Sub(b(p), b(q)), new(big.Int).Sub(b(r), b(s)))
	}
	random := func() point { return point{r.Int64N(4*fullTurn) - 2*fullTurn, r.Int64N(fullTurn) - halfTurn} }
	for i := range 100_000 {
		p, q, c := random(), random(), random()
		if i%2 == 0 { // on the line, or one unit off it
			q = point{p.X + 2*(q.X/4), p.Y + 2*(q.Y/4)}
			c = point{(p.X + q.X) / 2, (p.Y+q.Y)/2 + r.Int64N(3) - 1}
		}
		want := product(q.X, p.X, c.Y, p.Y).Cmp(product(q.Y, p.Y, c.X, p.X))
		if got := turn(p, q, c); got != want {
			t.Fatalf("turn(%v, %v, %v) = %d, want %d", p, q, c, got, want)
		}
	}
}

func TestLocate(t *testing.T) {
	yard := []ring{{{0, 0}, {9, 0}, {9, 9}, {0, 9}}, {{3, 3}, {3, 6}, {6, 6}, {6, 3}}}
	for p, want := range map[point]place{
		{1, 1}: inside, {4, 4}: outside, {10, 4}: outside, {-1, 3}: outside,
		{9, 4}: onEdge, {4, 0}: onEdge, {0, 0}: onEdge, {3, 5}: onEdge, {1, 3}: inside, {7, 6}: inside,
	} {
		if got := locate(p, p, yard); got != want {
			t.Errorf("locate(%d, %d) = %v, want %v", p.X, p.Y, got, want)
		}
	}
}

func TestRelate(t *testing.T) {
	m := 1e-5 // about 1.1 m
	base := shape(t, box(0, 0, 100*m, 100*m))
	l := []xy{{0, 0}, {400 * m, 0}, {400 * m, 400 * m}, {300 * m, 400 * m}, {300 * m, 100 * m}, {0, 100 * m}}
	u := []xy{{0, 0}, {300 * m, 0}, {300 * m, 300 * m}, {200 * m, 300 * m}, {200 * m, 100 * m}, {100 * m, 100 * m}, {100 * m, 300 * m}, {0, 300 * m}}
	yard := shape(t, box(0, 0, 300*m, 300*m), box(100*m, 100*m, 100*m, 100*m))

	for _, tc := range []struct {
		name string
		a, b Polygon
		want Relation
	}{
		{"far away", base, shape(t, box(1, 1, m*100, m*100)), Apart},
		{"1 m gap", base, shape(t, box(101*m, 0, 100*m, 100*m)), Apart},
		{"full side", base, shape(t, box(100*m, 0, 100*m, 100*m)), Side},
		{"part of a side", base, shape(t, box(100*m, 30*m, 100*m, 20*m)), Side},
		{"corner", base, shape(t, box(100*m, 100*m, 100*m, 100*m)), Corner},
		{"corner on a side", base, shape(t, []xy{{100 * m, 50 * m}, {150 * m, 20 * m}, {150 * m, 80 * m}}), Corner},
		{"partly over", base, shape(t, box(50*m, 50*m, 100*m, 100*m)), Overlap},
		{"cross with no corner inside", shape(t, box(0, 40*m, 120*m, 40*m)), shape(t, box(40*m, 0, 40*m, 120*m)), Overlap},
		{"inside", base, shape(t, box(20*m, 20*m, 10*m, 10*m)), Overlap},
		{"inside, against a side", base, shape(t, box(0, 0, 10*m, 100*m)), Overlap},
		{"1 cm over: the same fence", base, shape(t, box(100*m-1e-7, 0, 100*m, 100*m)), Side},
		{"1 cm short: the same fence", base, shape(t, box(100*m+1e-7, 0, 100*m, 100*m)), Side},
		{"20 cm over", base, shape(t, box(100*m-2e-6, 0, 100*m, 100*m)), Overlap},
		// The middle of an L or a U is outside it, so a test that looks at
		// corners, side midpoints and the centre misses these.
		{"same L twice", shape(t, l), shape(t, l), Overlap},
		{"same U twice", shape(t, u), shape(t, u), Overlap},
		{"same yard twice", yard, yard, Overlap},
		{"block in the notch of a U", shape(t, u), shape(t, box(100*m, 100*m, 100*m, 200*m)), Side},
		{"block fills the hole", yard, shape(t, box(100*m, 100*m, 100*m, 100*m)), Side},
		{"block loose in the hole", yard, shape(t, box(120*m, 120*m, 10*m, 10*m)), Apart},
		{"block larger than the hole", yard, shape(t, box(90*m, 90*m, 120*m, 120*m)), Overlap},
		{"block covers the yard", yard, shape(t, box(0, 0, 300*m, 300*m)), Overlap},
	} {
		if got := Relate(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
		if got := Relate(tc.b, tc.a); got != tc.want {
			t.Errorf("%s, swapped: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if !Within(shape(t, box(0, 0, 10*m, 100*m)), base) || Within(base, shape(t, box(0, 0, 10*m, 100*m))) {
		t.Error("Within is wrong for a strip along one side")
	}
	if Within(shape(t, box(100*m, 100*m, 100*m, 100*m)), yard) {
		t.Error("a block that fills a hole is not within the yard")
	}
	if Within(shape(t, box(0, 0, 300*m, 300*m)), yard) {
		t.Error("a block that covers a hole is not within the yard")
	}
}

// sharedArea is an independent check: it slices both shapes into thin
// horizontal lines and adds up the lengths that they have in common.
func sharedArea(a, b Polygon, lines int) float64 {
	spans := func(p Polygon, y float64) (xs []float64) {
		for _, r := range p.Rings() {
			for i := range len(r) - 1 {
				u, v := r[i], r[i+1]
				if (u[1] > y) != (v[1] > y) {
					xs = append(xs, u[0]+(y-u[1])*(v[0]-u[0])/(v[1]-u[1]))
				}
			}
		}
		for i := range xs {
			for k := i; k > 0 && xs[k] < xs[k-1]; k-- {
				xs[k], xs[k-1] = xs[k-1], xs[k]
			}
		}
		return xs
	}
	box := boundsOf(a.rings[0])
	lo, hi := float64(box.minY)/unitsPerDegree, float64(box.maxY)/unitsPerDegree
	var sum float64
	for i := range lines {
		y := lo + (hi-lo)*(float64(i)+.5)/float64(lines)
		sa, sb := spans(a, y), spans(b, y)
		for i := 0; i+1 < len(sa); i += 2 {
			for k := 0; k+1 < len(sb); k += 2 {
				sum += max(0, min(sa[i+1], sb[k+1])-max(sa[i], sb[k]))
			}
		}
	}
	return sum * (hi - lo) / float64(lines) * 111_000 * 111_000
}

func TestRelateMatchesSlicing(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	star := func(cx, cy float64) (Polygon, bool) {
		n := 3 + r.IntN(9)
		pts := make([]xy, n)
		for i := range pts {
			sin, cos := math.Sincos(2 * math.Pi * (float64(i) + .8*r.Float64()) / float64(n))
			size := .0002 + .001*r.Float64()
			pts[i] = xy{cx + size*cos, cy + size*sin}
		}
		p, err := New(closed([][]xy{pts}))
		return p, err == nil
	}
	seen := map[Relation]int{}
	for range 4000 {
		a, okA := star(10, .001)
		b, okB := star(10+.0024*r.Float64(), .001+.001*r.Float64())
		if !okA || !okB {
			continue
		}
		got, area := Relate(a, b), sharedArea(a, b, 400)
		if area > 5 && got != Overlap || area == 0 && got == Overlap && sharedArea(a, b, 40_000) == 0 {
			t.Fatalf("Relate = %v, but slicing finds %.3f m² in common\n%v\n%v", got, area, a.Rings(), b.Rings())
		}
		if back := Relate(b, a); back != got {
			t.Fatalf("Relate = %v one way and %v the other", got, back)
		}
		seen[got]++
	}
	if seen[Overlap] < 500 || seen[Apart] < 500 {
		t.Fatalf("the test did not see enough of each case: %v", seen)
	}
}

// block returns a slanted grid of plots whose corners are rounded to the
// given number of decimals, as they would be in a file.
func block(t testing.TB, cols, rows int, angle float64, decimals int) (whole Polygon, plots []Polygon) {
	const w, h = .0004, .0003
	unit := math.Pow10(decimals)
	sin, cos := math.Sincos(angle)
	at := func(x, y float64) xy {
		return xy{math.Round((-30+x*cos-y*sin)*unit) / unit, math.Round((45+x*sin+y*cos)*unit) / unit}
	}
	W, H := w*float64(cols), h*float64(rows)
	whole = shape(t, []xy{at(0, 0), at(W, 0), at(W, H), at(0, H)})
	for j := range rows {
		// Alternate rows are shifted, so corners land part-way along the
		// slanted sides of the row above and below.
		cut := []float64{0}
		for i := 1; i < cols; i++ {
			cut = append(cut, w*(float64(i)+.37*float64(j%2)))
		}
		cut = append(cut, W)
		for i := range cols {
			y := h * float64(j)
			plots = append(plots, shape(t, []xy{at(cut[i], y), at(cut[i+1], y), at(cut[i+1], y+h), at(cut[i], y+h)}))
		}
	}
	return whole, plots
}

// settle lines each shape up with those before it, as a register does.
func settle(t testing.TB, shapes []Polygon) []Polygon {
	t.Helper()
	var out []Polygon
	for _, p := range shapes {
		q, err := Adjoin(p, out)
		if err != nil {
			t.Fatal(err)
		}
		for i, o := range out {
			if RelateLinedUp(o, q) == Overlap {
				t.Fatalf("shapes %d and %d overlap", i, len(out))
			}
		}
		out = append(out, q)
	}
	return out
}

func TestSlantedBlockTilesAtEveryAngle(t *testing.T) {
	for _, decimals := range []int{7, 8, 9} {
		for deg := 0; deg < 360; deg += 7 {
			whole, plots := block(t, 4, 3, float64(deg)*math.Pi/180, decimals)
			if err := CheckTiling(whole, plots); err != nil {
				t.Fatalf("%d decimals, %d degrees: %v", decimals, deg, err)
			}
			for i, p := range plots {
				for _, q := range plots[:i] {
					if Relate(p, q) == Overlap {
						t.Fatalf("%d decimals, %d degrees: neighbours overlap", decimals, deg)
					}
				}
			}
			joined, err := Union(settle(t, plots))
			if err != nil {
				t.Fatalf("%d decimals, %d degrees: %v", decimals, deg, err)
			}
			if d := math.Abs(joined.AreaSqM() - whole.AreaSqM()); d > 5 {
				t.Fatalf("the joined block differs by %.2f m²", d)
			}
		}
	}
}

func TestCheckTilingRefuses(t *testing.T) {
	m := 1e-5
	whole := shape(t, box(0, 0, 200*m, 100*m))
	left := shape(t, box(0, 0, 100*m, 100*m))
	right := shape(t, box(100*m, 0, 100*m, 100*m))
	for name, tc := range map[string]struct {
		parts []Polygon
		want  error
	}{
		"nothing":        {nil, ErrGap},
		"one missing":    {[]Polygon{left}, ErrGap},
		"strip missing":  {[]Polygon{left, shape(t, box(101*m, 0, 99*m, 100*m))}, ErrGap},
		"twice the same": {[]Polygon{left, left, right}, ErrPartsOverlap},
		"overlap":        {[]Polygon{shape(t, box(0, 0, 120*m, 100*m)), right}, ErrPartsOverlap},
		"outside":        {[]Polygon{shape(t, box(-50*m, 0, 150*m, 100*m)), right}, ErrOutside},
		// Under half a square metre: small enough to hide inside an area
		// tolerance, and still a hole in the register.
		"tiny inner gap": {[]Polygon{shape(t, box(0, 0, 100*m, 100*m), box(50*m, 50*m, .5*m, .5*m)), right}, ErrGap},
		// The overlap and the gap have equal areas.
		"gap hides behind overlap": {[]Polygon{shape(t, box(0, 0, 110*m, 100*m)), shape(t, box(100*m, 0, 90*m, 100*m))}, ErrPartsOverlap},
	} {
		if err := CheckTiling(whole, tc.parts); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", name, err, tc.want)
		}
	}
	if err := CheckTiling(whole, []Polygon{left, right}); err != nil {
		t.Error(err)
	}

	yard := shape(t, box(0, 0, 300*m, 300*m), box(100*m, 100*m, 100*m, 100*m))
	c := []Polygon{
		shape(t, box(0, 0, 100*m, 300*m)), shape(t, box(200*m, 0, 100*m, 300*m)),
		shape(t, box(100*m, 0, 100*m, 100*m)), shape(t, box(100*m, 200*m, 100*m, 100*m)),
	}
	if err := CheckTiling(yard, c); err != nil {
		t.Errorf("four parts round a hole: %v", err)
	}
	if err := CheckTiling(yard, append(c, shape(t, box(100*m, 100*m, 100*m, 100*m)))); !errors.Is(err, ErrOutside) {
		t.Errorf("a part that fills the hole: got %v", err)
	}
	if joined, err := Union(settle(t, c)); err != nil || len(joined.Rings()) != 2 {
		t.Errorf("the union must keep the hole: %v %v", joined.Rings(), err)
	}
}

func TestUnionRefuses(t *testing.T) {
	m := 1e-5
	a := shape(t, box(0, 0, 100*m, 100*m))
	for name, b := range map[string]Polygon{
		"apart":          shape(t, box(200*m, 0, 100*m, 100*m)),
		"only a corner":  shape(t, box(100*m, 100*m, 100*m, 100*m)),
		"20 cm of a gap": shape(t, box(100*m+2e-6, 0, 100*m, 100*m)),
	} {
		if _, err := Union([]Polygon{a, b}); !errors.Is(err, ErrNotOnePiece) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	for name, b := range map[string]Polygon{"itself": a, "overlapping": shape(t, box(50*m, 50*m, 100*m, 100*m))} {
		if _, err := Union([]Polygon{a, b}); err == nil {
			t.Errorf("%s: joined", name)
		}
	}
	if _, err := Union([]Polygon{a, a}); !errors.Is(err, ErrPartsOverlap) {
		t.Errorf("itself: got %v, want ErrPartsOverlap", err)
	}
	if _, err := Union(nil); !errors.Is(err, ErrNotOnePiece) {
		t.Errorf("nothing: got %v", err)
	}
}

func TestAntimeridian(t *testing.T) {
	parts := [][]xy{
		{{179.999, 0}, {-179.999, 0}, {-179.999, .001}, {179.999, .001}},
		{{-179.999, 0}, {-179.998, 0}, {-179.998, .001}, {-179.999, .001}},
		{{179.998, 0}, {179.999, 0}, {179.999, .001}, {179.998, .001}},
	}
	mid, east, west := shape(t, parts[0]), shape(t, parts[1]), shape(t, parts[2])
	same := shape(t, box(10, 0, .002, .001))
	if d := math.Abs(mid.AreaSqM() - same.AreaSqM()); d > .001 {
		t.Errorf("area across the line is %.3f m², elsewhere %.3f m²", mid.AreaSqM(), same.AreaSqM())
	}
	for _, p := range []Polygon{east, west} {
		if Relate(mid, p) != Side || Relate(p, mid) != Side {
			t.Error("a neighbour across the antimeridian was missed")
		}
		if Relate(p, p) != Overlap {
			t.Error("a parcel next to the antimeridian must overlap itself")
		}
	}
	over := shape(t, box(-179.9995, 0, .001, .001))
	if Relate(mid, over) != Overlap || Relate(over, mid) != Overlap {
		t.Error("an overlap across the antimeridian was missed")
	}
	// 180 and -180 are the same meridian.
	if got := Relate(shape(t, box(179.999, 0, .001, .001)), shape(t, box(-180, 0, .001, .001))); got != Side {
		t.Errorf("parcels on either side of 180 degrees: %v", got)
	}
	joined, err := Union(settle(t, []Polygon{west, mid, east}))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range joined.Rings()[0] {
		if math.Abs(p[0]) > 180 {
			t.Errorf("longitude %v is out of range", p[0])
		}
	}
	data, _ := json.Marshal(joined)
	var back Polygon
	if err := json.Unmarshal(data, &back); err != nil || math.Abs(back.AreaSqM()-joined.AreaSqM()) > 1e-6 {
		t.Errorf("round trip: %v", err)
	}
	yard := shape(t, parts[0], []xy{{179.9995, .0002}, {-179.9995, .0002}, {-179.9995, .0008}, {179.9995, .0008}})
	if yard.AreaSqM() >= mid.AreaSqM() {
		t.Error("a hole across the antimeridian was not subtracted")
	}
}

// cellArea integrates the area element of the ellipsoid directly, without the
// closed form that the package uses.
func cellArea(lat0, lat1, width float64) float64 {
	const n = 2000
	var sum float64
	for i := range n {
		phi := (lat0 + (lat1-lat0)*(float64(i)+.5)/n) * math.Pi / 180
		w := 1 - ecc2*math.Sin(phi)*math.Sin(phi)
		sum += semiMajor * (1 - ecc2) / math.Pow(w, 1.5) * semiMajor / math.Sqrt(w) * math.Cos(phi)
	}
	return sum * (lat1 - lat0) / n * math.Pi / 180 * width * math.Pi / 180
}

func TestArea(t *testing.T) {
	// The published surface area of the WGS84 ellipsoid.
	if got := 4 * math.Pi * stripArea(math.Pi/2); math.Abs(got-510_065_621.724e6) > 1e6 {
		t.Errorf("whole Earth: %.0f m²", got)
	}
	for _, lat := range []float64{-84, -45, -10, 0, 30, 60, 84} {
		for _, size := range []float64{.0001, .01, .9} {
			got, want := shape(t, box(20, lat, size, size)).AreaSqM(), cellArea(lat, lat+size, size)
			if math.Abs(got-want) > want*1e-7 {
				t.Errorf("latitude %v, size %v: %.6f m², want %.6f m²", lat, size, got, want)
			}
		}
	}
	yard := shape(t, box(0, 0, .003, .003), box(.001, .001, .001, .001)).AreaSqM()
	if want := cellArea(0, .003, .003) - cellArea(.001, .002, .001); math.Abs(yard-want) > .01 {
		t.Errorf("yard: %.3f m², want %.3f m²", yard, want)
	}
	// Cutting a large triangle through its slanted side must lose nothing.
	a, b, c, mid := xy{0, 50}, xy{.8, 50}, xy{.8, 50.8}, xy{.4, 50.4}
	whole := shape(t, []xy{a, b, c}).AreaSqM()
	parts := shape(t, []xy{a, b, mid}).AreaSqM() + shape(t, []xy{b, c, mid}).AreaSqM()
	if math.Abs(whole-parts) > .01 {
		t.Errorf("parts differ from the whole by %.4f m² of %.0f m²", parts-whole, whole)
	}
}

func TestGeoJSON(t *testing.T) {
	const square = `"coordinates":[[[0,0,12.5],[0,0.001,12],[0.001,0.001,12],[0.001,0,12],[0,0,12.5]]]`
	var p Polygon
	if err := json.Unmarshal([]byte(`{"type":"Polygon",`+square+`}`), &p); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	// Written counterclockwise, although it was read clockwise.
	if want := `{"type":"Polygon","coordinates":[[[0.001,0],[0.001,0.001],[0,0.001],[0,0],[0.001,0]]]}`; string(data) != want {
		t.Errorf("got  %s\nwant %s", data, want)
	}
	for name, bad := range map[string]string{
		"multipolygon": `{"type":"MultiPolygon","coordinates":[]}`,
		"feature":      `{"type":"Feature","geometry":null}`,
		"old crs":      `{"type":"Polygon","crs":{"type":"name","properties":{"name":"EPSG:3857"}},` + square + `}`,
		"empty":        `{"type":"Polygon","coordinates":[]}`,
		"missing":      `{"type":"Polygon"}`,
		"short":        `{"type":"Polygon","coordinates":[[[0],[1],[2],[0]]]}`,
	} {
		if err := json.Unmarshal([]byte(bad), &p); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func FuzzPolygonJSON(f *testing.F) {
	f.Add(`{"type":"Polygon","coordinates":[[[0,0],[0.001,0],[0.001,0.001],[0,0.001],[0,0]]]}`)
	f.Add(`{"type":"Polygon","coordinates":[[[179.9995,0],[-179.9995,0],[-179.9995,0.001],[179.9995,0.001],[179.9995,0]]]}`)
	f.Fuzz(func(t *testing.T, in string) {
		var p Polygon
		if len(in) > 4000 || json.Unmarshal([]byte(in), &p) != nil || strings.TrimSpace(in) == "null" {
			return
		}
		if area := p.AreaSqM(); !(area > 0) {
			t.Fatalf("a valid polygon has area %v", area)
		}
		if Relate(p, p) != Overlap || CheckTiling(p, []Polygon{p}) != nil {
			t.Fatal("a valid polygon must overlap and tile itself")
		}
		data, _ := json.Marshal(p)
		var q Polygon
		if err := json.Unmarshal(data, &q); err != nil {
			t.Fatalf("does not read back: %v", err)
		}
		if again, _ := json.Marshal(q); string(again) != string(data) {
			t.Fatalf("changes on the way through:\n%s\n%s", data, again)
		}
	})
}
