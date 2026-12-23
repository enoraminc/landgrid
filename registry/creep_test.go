package registry

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/enoraminc/landgrid/geo"
)

// The tests in this file measure with their own arithmetic, in metres on a
// flat map, against a copy of the outline taken when it was registered.

type spot = [2]float64

func flat(p spot) spot { return spot{(p[0] + 30) * 78846.8, (p[1] - 45) * 111131.8} }

// land is a shape in metres: the outer ring, then the holes. Low and high are
// the corners of the box around it.
type land struct {
	rings     [][]spot
	low, high spot
}

func measured(p geo.Polygon) land {
	out := land{low: spot{math.Inf(1), math.Inf(1)}, high: spot{math.Inf(-1), math.Inf(-1)}}
	for _, r := range p.Rings() {
		var ring []spot
		for _, c := range r[1:] {
			q := flat(c)
			ring = append(ring, q)
			for k := range q {
				out.low[k], out.high[k] = min(out.low[k], q[k]), max(out.high[k], q[k])
			}
		}
		out.rings = append(out.rings, ring)
	}
	return out
}

// near reports whether the boxes of l and of the side ab are within 1 cm.
func (l land) near(a, b spot) bool {
	for k := range a {
		if max(a[k], b[k])+.01 < l.low[k] || min(a[k], b[k])-.01 > l.high[k] {
			return false
		}
	}
	return true
}

func (l land) covers(p spot) bool {
	in := false
	for _, ring := range l.rings {
		for i, a := range ring {
			b := ring[(i+1)%len(ring)]
			if (a[1] > p[1]) != (b[1] > p[1]) && p[0] < a[0]+(p[1]-a[1])*(b[0]-a[0])/(b[1]-a[1]) {
				in = !in
			}
		}
	}
	return in
}

// ground is what each owner has registered, as it was stored on that day.
type ground map[string][]land

func (g ground) register(t *testing.T, r *Registry, owner string, shape geo.Polygon) Parcel {
	t.Helper()
	p := must(r.Register("ann", owner, "D", shape))
	g[owner] = append(g[owner], measured(p.Shape))
	return p
}

// check walks along every side as it was registered, and along every side as it
// is now, 0.21 mm to the left and to the right of it. Each place must belong to
// the same owner, and to as many of his parcels, as on the first day. The only
// places left out are those within 0.2 mm of a cut that is in use now, where two
// parts may leave a sliver.
//
// The README gives 0.2 mm: both the side as it was registered and the side as it
// is now may be 0.1 mm from their line.
func (g ground) check(t *testing.T, r *Registry) {
	t.Helper()
	now := ground{}
	for _, p := range r.Active() {
		now[p.Owner] = append(now[p.Owner], measured(p.Shape))
	}
	count := func(plots []land, p spot) (n int) {
		for _, plot := range plots {
			if plot.covers(p) {
				n++
			}
		}
		return n
	}
	walk := func(what string, a, b spot, places float64) {
		const beside = .00021
		long := math.Hypot(b[0]-a[0], b[1]-a[1])
		ux, uy := (b[0]-a[0])/long, (b[1]-a[1])/long
		off := func(p spot) bool { return math.Abs((p[0]-a[0])*uy-(p[1]-a[1])*ux) > beside }
		was, is := ground{}, ground{}
		var others [][2]spot // the present sides near ab that do not run along it
		for owner := range g {
			away := func(l land) bool { return !l.near(a, b) }
			was[owner] = slices.DeleteFunc(slices.Clone(g[owner]), away)
			is[owner] = slices.DeleteFunc(slices.Clone(now[owner]), away)
			for _, plot := range is[owner] {
				plot.sides(func(u, v spot) {
					if off(u) || off(v) {
						others = append(others, [2]spot{u, v})
					}
				})
			}
		}
		for s := .05; s < long-.05; s += max(.049, long/places) {
			for _, in := range []float64{beside, -beside} {
				p := spot{a[0] + s*ux - in*uy, a[1] + s*uy + in*ux}
				for owner := range g {
					before, after := count(was[owner], p), count(is[owner], p)
					if before != after && !slices.ContainsFunc(others, func(o [2]spot) bool { return apart(p, o[0], o[1]) < .0002 }) {
						t.Fatalf("after %d changes, %.2f mm beside %s side from %v to %v, %.2f m along it: %s had it %d times and has it %d times",
							len(r.Journal()), in*1000, what, a, b, s, owner, before, after)
					}
				}
			}
		}
	}
	for owner := range g {
		for _, plot := range g[owner] {
			plot.sides(func(a, b spot) { walk("the registered", a, b, 1000) })
		}
		for _, plot := range now[owner] {
			plot.sides(func(a, b spot) { walk("the present", a, b, 100) })
		}
	}
}

// sides calls f for every side.
func (l land) sides(f func(a, b spot)) {
	for _, ring := range l.rings {
		for i, a := range ring {
			f(a, ring[(i+1)%len(ring)])
		}
	}
}

// apart is the distance from p to the side ab.
func apart(p, a, b spot) float64 {
	dx, dy := b[0]-a[0], b[1]-a[1]
	f := min(1, max(0, ((p[0]-a[0])*dx+(p[1]-a[1])*dy)/(dx*dx+dy*dy)))
	return math.Hypot(p[0]-a[0]-f*dx, p[1]-a[1]-f*dy)
}

// checkMergesBack merges everything that an owner has and wants to see exactly
// the registered corners again.
func checkMergesBack(t *testing.T, r *Registry, owner string, registered geo.Polygon) {
	t.Helper()
	var ids []string
	var last geo.Polygon
	for _, p := range r.Active() {
		if p.Owner == owner {
			ids, last = append(ids, p.ID), p.Shape
		}
	}
	if len(ids) > 1 {
		m, err := r.Merge("eve", ids, "D")
		if err != nil {
			t.Fatalf("the parts of %s do not merge: %v", owner, err)
		}
		last = m.Shape
	}
	if !sameCorners(last, registered) {
		t.Errorf("the merged parcel of %s is not the registered one", owner)
	}
}

// creep cuts a parcel again and again, each time 10.5 cm further along, and
// puts the new corner a little beside the boundary as it is at that moment. It
// either merges the two parts back or goes on with the rest. It returns the
// number of cuts that were accepted.
func creep(t *testing.T, r *Registry, id string, angle, length, height, beside float64, merge bool, most int) int {
	t.Helper()
	sin, cos := math.Sincos(angle)
	type corner struct{ local, degrees spot }
	done := 0
	for x := .105; x < length-.2 && done < most; x += .105 {
		var low, high []corner // the two long sides, from left to right
		for _, c := range must(r.Parcel(id)).Shape.Rings()[0][1:] {
			p := flat(c)
			k := corner{spot{p[0]*cos + p[1]*sin, p[1]*cos - p[0]*sin}, c}
			if k.local[1] < height/2 {
				low = append(low, k)
			} else {
				high = append(high, k)
			}
		}
		var parts [2][]spot // left and right, counterclockwise
		var cut [2]spot
		for i, side := range [][]corner{low, high} {
			slices.SortFunc(side, func(a, b corner) int { return int(math.Copysign(1, a.local[0]-b.local[0])) })
			n := slices.IndexFunc(side, func(k corner) bool { return k.local[0] > x })
			a, b := side[n-1].local, side[n].local
			y := a[1] + (x-a[0])*(b[1]-a[1])/(b[0]-a[0]) + []float64{beside, -beside}[i]
			cut[i] = spot{-30 + (x*cos-y*sin)/78846.8, 45 + (x*sin+y*cos)/111131.8}
			var left, right []spot
			for k, c := range side {
				if k < n {
					left = append(left, c.degrees)
				} else {
					right = append(right, c.degrees)
				}
			}
			if i == 0 {
				parts[0] = append(append(parts[0], left...), cut[0])
				parts[1] = append(append(parts[1], cut[0]), right...)
			} else {
				slices.Reverse(left)
				slices.Reverse(right)
				parts[0] = append(append(parts[0], cut[1]), left...)
				parts[1] = append(append(parts[1], right...), cut[1])
			}
		}
		var shapes []geo.Polygon
		for _, p := range parts {
			shapes = append(shapes, must(geo.New([][]spot{append(p, p[0])})))
		}
		out, err := r.Subdivide("eve", id, shapes)
		if err != nil {
			continue
		}
		done++
		id = out[1].ID
		if merge {
			id = must(r.Merge("eve", []string{out[0].ID, out[1].ID}, "D")).ID
		}
	}
	return done
}

// No number of cuts may move a side by more than the rounding of one corner.
func TestManyCutsDoNotMoveASide(t *testing.T) {
	for _, length := range []float64{30, 60, 100} {
		for _, merge := range []bool{true, false} {
			for i, beside := range []float64{.14, .2, 1, 19, -.14, -.2, -1, -19} {
				angle := float64(i%3) * .7
				t.Run(fmt.Sprintf("%v m, merge %v, %v mm inside", length, merge, beside), func(t *testing.T) {
					t.Parallel()
					r := New()
					box := func(x0, y0, x1, y1 float64) geo.Polygon {
						return metres(t, angle, 9, spot{x0, y0}, spot{x1, y0}, spot{x1, y1}, spot{x0, y1})
					}
					g := ground{}
					p := g.register(t, r, "Bob", box(0, 0, length, 50))
					g.register(t, r, "Carl", box(0, 50, length, 60))
					most := 700
					if !merge {
						most = 200 // every part stays, and each is compared with all others
					}
					want := int(min(float64(most), length/.105-20))
					if n := creep(t, r, p.ID, angle, length, 50, beside/1000, merge, most); n < want {
						t.Fatalf("only %d cuts were accepted, want %d", n, want)
					}
					g.check(t, r)
					checkMergesBack(t, r, "Bob", p.Shape)
					must(Read(bytes.NewReader(file(r.Journal()))))
				})
			}
		}
	}
}

// The attack that got past the line of each side: cut a thin wedge off a side,
// give the other part a corner on the wedge where it is 2 cm wide, and merge in
// an order that drops the tip. The cut would then have become the outer side.
func TestAWedgeCannotReplaceASide(t *testing.T) {
	for _, length := range []float64{60, 110, 400, 2000} {
		for _, from := range []int{0, 1} { // the apex at one end and at the other
			for _, wide := range []float64{.012, .02, .03} {
				t.Run(fmt.Sprintf("%v m, end %d, %v mm wide", length, from, wide*1000), func(t *testing.T) {
					y := func(v float64) float64 { return []float64{v, length - v}[from] }
					turn := func(c ...spot) geo.Polygon { // the mirror image runs the other way round
						if from == 1 {
							slices.Reverse(c)
						}
						return metres(t, 0, 9, c...)
					}
					r, g := New(), ground{}
					p := g.register(t, r, "Bob", turn(spot{0, y(0)}, spot{100, y(0)}, spot{100, y(length)}, spot{0, y(length)}))
					id := p.ID
					accepted := 0
					for range 4 {
						// The wedge has its tip at the start of the side x = 0.
						far := length - .5
						wedge := turn(spot{0, y(0)}, spot{.12, y(far)}, spot{0, y(far)})
						rest := turn(spot{0, y(0)}, spot{100, y(0)}, spot{100, y(length)}, spot{0, y(length)}, spot{0, y(far)}, spot{.12, y(far)})
						one := must(r.Subdivide("eve", id, []geo.Polygon{wedge, rest}))
						at := far * wide / .12
						low := turn(spot{0, y(0)}, spot{100, y(0)}, spot{100, y(length * .9)}, spot{wide, y(at)})
						high := turn(spot{wide, y(at)}, spot{100, y(length * .9)}, spot{100, y(length)}, spot{0, y(length)}, spot{0, y(far)}, spot{.12, y(far)})
						two, err := r.Subdivide("eve", one[1].ID, []geo.Polygon{low, high})
						if err != nil {
							t.Fatal(err)
						}
						g.check(t, r)
						ids := []string{two[0].ID, two[1].ID}
						if m, err := r.Merge("eve", []string{two[1].ID, one[0].ID}, "D"); err == nil {
							accepted++
							g.check(t, r)
							ids = []string{m.ID, two[0].ID}
						} else {
							ids = append(ids, one[0].ID)
						}
						id = must(r.Merge("eve", ids, "D")).ID
						g.check(t, r)
					}
					checkMergesBack(t, r, "Bob", p.Shape)
					if _, err := r.Register("eve", "Eve", "D", metres(t, 0, 9, spot{-9, 0}, spot{.03, 0}, spot{.03, length}, spot{-9, length})); !errors.Is(err, ErrOverlap) {
						t.Errorf("a claim to 3 cm of the parcel: got %v, want ErrOverlap (%d merges of the wedge)", err, accepted)
					}
					must(Read(bytes.NewReader(file(r.Journal()))))
				})
			}
		}
	}
}

// A thin wedge lies between two parcels, which therefore meet only at its tip.
// Near the tip they are less than 2 cm apart, but that does not make them
// neighbours.
func TestAThinWedgeKeepsParcelsApart(t *testing.T) {
	r := New()
	west := must(r.Register("ann", "Ann", "D", rect(t, -10, 0, 0, 10)))
	east := must(r.Register("ann", "Ann", "D", rect(t, 0, 0, 10, 10)))
	at := func(c ...spot) geo.Polygon { return metres(t, 0, 9, c...) }
	one := must(r.Subdivide("ann", east.ID, []geo.Polygon{
		at(spot{0, 0}, spot{.2, 10}, spot{0, 10}), at(spot{0, 0}, spot{10, 0}, spot{10, 10}, spot{.2, 10})}))
	two := must(r.Subdivide("ann", one[1].ID, []geo.Polygon{
		at(spot{0, 0}, spot{10, 0}, spot{10, .75}, spot{.015, .75}), at(spot{.015, .75}, spot{10, .75}, spot{10, 10}, spot{.2, 10})}))
	if got, want := must(r.Neighbours(two[0].ID)), []string{one[0].ID, two[1].ID}; !slices.Equal(got, want) {
		t.Errorf("neighbours = %v, want %v; %s is on the other side of the wedge", got, want, west.ID)
	}
}

// grid is a place in whole nano-degrees, for corners that must be exact.
type grid struct{ x, y int64 }

func exact(corners ...grid) geo.Polygon {
	var ring []spot
	for _, c := range append(corners, corners[0]) {
		ring = append(ring, spot{float64(c.x) / 1e9, float64(c.y) / 1e9})
	}
	return must(geo.New([][]spot{ring}))
}

// perUnit is the length of a nano-degree east and north, on the ellipsoid.
func perUnit(lat int64) (east, north float64) {
	const a, e2, unit = 6378137.0, 0.0066943799901413165, math.Pi / 180 / 1e9
	sin, cos := math.Sincos(float64(lat) * unit)
	w := 1 - e2*sin*sin
	return a / math.Sqrt(w) * cos * unit, a * (1 - e2) / (w * math.Sqrt(w)) * unit
}

// beside is the distance of p to the left of the line from a to b.
func beside(p, a, b grid, lat int64) float64 {
	east, north := perUnit(lat)
	px, py := float64(p.x-a.x)*east, float64(p.y-a.y)*north
	bx, by := float64(b.x-a.x)*east, float64(b.y-a.y)*north
	return (bx*py - by*px) / math.Hypot(bx, by)
}

// The same attack with the corner on the wedge chosen to a fraction of a
// micrometre. It is over 2 cm from the side if a degree is measured at one end
// of the parcel, and under 2 cm if it is measured at the other. One such round
// used to move a side by 20 mm, and four rounds by up to 70 mm.
func TestATunedWedgeCannotReplaceASide(t *testing.T) {
	for _, length := range []float64{60, 110, 400, 2000} {
		t.Run(fmt.Sprint(length, " m"), func(t *testing.T) {
			east, north := perUnit(45e9)
			at := func(x, y float64) grid {
				return grid{-30e9 + int64(math.Round(x/east)), 45e9 + int64(math.Round(y/north))}
			}
			a, b, c, d := at(0, 0), at(100, .7), at(102, length), at(3.3, length-.4)
			// The side goes from d to a. The wedge a, k, z has its tip at a.
			ux, uy := 3.3/math.Hypot(3.3, length-.4), (length-.4)/math.Hypot(3.3, length-.4)
			far := math.Hypot(3.3, length-.4) - .12
			z, k := at(far*ux, far*uy), at(far*ux+.103*uy, far*uy-.103*ux)

			var tuned []grid
			vx, vy := far*ux+.103*uy, far*uy-.103*ux
			for f := .02/.103 - .02; f < .02/.103+.02 && len(tuned) < 3; f += .00004 / far {
				for i := -3.; i <= 3; i++ {
					p := at(f*vx+i*.00005*uy, f*vy-i*.00005*ux)
					if beside(p, z, a, a.y) > .02+1e-11 && beside(p, z, a, c.y) < .02-1e-11 && math.Abs(beside(p, k, a, a.y)) < .00009 {
						tuned = append(tuned, p)
						break
					}
				}
			}
			if len(tuned) == 0 {
				t.Fatal("no such corner was found")
			}
			x := grid{b.x + (c.x-b.x)*93/100, b.y + (c.y-b.y)*93/100}
			for _, p := range tuned {
				r, g := New(), ground{}
				bob := g.register(t, r, "Bob", exact(c, d, a, b))
				one := must(r.Subdivide("eve", bob.ID, []geo.Polygon{exact(a, k, z), exact(c, d, z, k, a, b)}))
				two := must(r.Subdivide("eve", one[1].ID, []geo.Polygon{exact(a, b, x, p), exact(c, d, z, k, p, x)}))
				g.check(t, r)
				if m, err := r.Merge("eve", []string{two[1].ID, one[0].ID}, "D"); err == nil {
					g.check(t, r)
					must(r.Merge("eve", []string{m.ID, two[0].ID}, "D"))
				}
				g.check(t, r)
				checkMergesBack(t, r, "Bob", bob.Shape)
			}
		})
	}
}

// Both halves of a parcel are cut on their own, at places that are 1.9 cm
// apart. The second cut goes to the corner that the first one made.
func TestTwoCutsThatShouldMeet(t *testing.T) {
	r, g := New(), ground{}
	p := g.register(t, r, "Ann", rect(t, 0, 0, 40, 40))
	half := must(r.Subdivide("ann", p.ID, []geo.Polygon{rect(t, 0, 0, 20, 40), rect(t, 20, 0, 40, 40)}))
	left := must(r.Subdivide("ann", half[0].ID, []geo.Polygon{rect(t, 0, 0, 20, 20), rect(t, 0, 20, 20, 40)}))
	right := must(r.Subdivide("ann", half[1].ID, []geo.Polygon{rect(t, 20, 0, 40, 20.019), rect(t, 20, 20.019, 40, 40)}))
	before := measured(right[1].Shape).rings[0]
	low := must(r.Merge("ann", []string{left[0].ID, right[0].ID}, "D"))
	g.check(t, r)
	// The merge must not open a gap to the upper part.
	for _, c := range before {
		if c[1] < 30 && !slices.Contains(measured(low.Shape).rings[0], c) {
			t.Errorf("the corner %v is no longer a corner of the lower part", c)
		}
	}
	checkMergesBack(t, r, "Ann", p.Shape)
}

// Long random runs of cuts that are off by up to 1 cm, and merges. Everything
// is compared with what was registered, by separate arithmetic.
func TestLongRunsKeepTheRegisteredGround(t *testing.T) {
	for _, survey := range []float64{0, .007} { // how far the first surveys are off
		for seed := range uint64(8) {
			t.Run(fmt.Sprintf("surveys %v mm off, %d", survey*1000, seed), func(t *testing.T) {
				t.Parallel()
				random := rand.New(rand.NewPCG(seed, 99))
				angle := random.Float64() * 2 * math.Pi
				r, g := New(), ground{}
				off := func(v float64) float64 { return v + (random.Float64()*2-1)*survey }
				for i := range 4 {
					// Two plots each, with sides that end part-way along others.
					x, y, w := float64(i%2)*30, float64(i/2)*20, 30.0
					if i/2 == 1 {
						x, w = []float64{0, 40}[i%2], []float64{40, 20}[i%2]
					}
					g.register(t, r, []string{"Ann", "Bob"}[i/2], metres(t, angle, 9, spot{off(x), off(y)}, spot{off(x + w), off(y)},
						spot{off(x + w), off(y + 20)}, spot{off(x), off(y + 20)}))
				}
				// What each owner's two plots give when they are merged at once.
				whole := map[string]geo.Polygon{}
				first := must(Read(bytes.NewReader(file(r.Journal()))))
				for i, owner := range []string{"Ann", "Bob"} {
					whole[owner] = must(first.Merge("ann", []string{fmt.Sprintf("P-%04d", 2*i+1), fmt.Sprintf("P-%04d", 2*i+2)}, "D")).Shape
				}
				done := map[Op]int{}
				for step := range 3000 {
					active := r.Active()
					p := active[random.IntN(len(active))]
					if len(active) < 14 && random.IntN(2) == 0 {
						if rings := p.Shape.Rings(); len(rings) == 1 {
							if _, err := r.Subdivide("eve", p.ID, cut(random, rings[0][1:])); err == nil {
								done[OpSubdivide]++
							}
						}
					} else {
						near := must(r.Neighbours(p.ID))
						random.Shuffle(len(near), func(i, k int) { near[i], near[k] = near[k], near[i] })
						for _, id := range near {
							if _, err := r.Merge("eve", []string{p.ID, id}, "D"); err == nil {
								done[OpMerge]++
								break
							}
						}
					}
					if step%100 == 0 {
						g.check(t, r)
					}
				}
				g.check(t, r)
				checkApart(t, r)
				for owner, shape := range whole {
					checkMergesBack(t, r, owner, shape)
				}
				must(Read(bytes.NewReader(file(r.Journal()))))
				if done[OpSubdivide] < 400 || done[OpMerge] < 400 {
					t.Errorf("the test did too little: %v", done)
				}
			})
		}
	}
}

func sameCorners(p, q geo.Polygon) bool {
	a, b := p.Rings()[0][1:], q.Rings()[0][1:]
	return len(a) == len(b) && !slices.ContainsFunc(a, func(c spot) bool { return !slices.Contains(b, c) })
}

// Three plots meet at a corner, each surveyed 1.9 cm lower than the one before.
// The second is lined up with the first. The third is then 3.8 cm away from the
// corner, which is too far, so it does not share a side with either of them.
// Merging may not close that wedge, in any order.
func TestSurveyErrorsDoNotAddUp(t *testing.T) {
	r, g := New(), ground{}
	a := g.register(t, r, "Bob", rect(t, 0, 0, 10, 10))
	b := g.register(t, r, "Bob", rect(t, -10, -.019, 0, 10))
	c := g.register(t, r, "Bob", rect(t, -10, -10, 0, -.038))
	ab := must(r.Merge("eve", []string{b.ID, a.ID}, "D"))
	for _, ids := range [][]string{{c.ID, ab.ID}, {ab.ID, c.ID}} {
		if _, err := r.Merge("eve", ids, "D"); !errors.Is(err, geo.ErrNotOnePiece) {
			t.Errorf("got %v, want ErrNotOnePiece", err)
		}
	}
	g.check(t, r)
	must(Read(bytes.NewReader(file(r.Journal()))))
}
