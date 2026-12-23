package geo

import (
	"cmp"
	"fmt"
	"slices"
)

// Adjoin lines a new shape up with parcels that are there already. Where its
// boundary is within Tolerance of theirs it takes over their lines and corners.
// The neighbours do not change. The result is the shape to keep.
//
// This is the only place where two surveys of one fence are made to agree.
// Afterwards they are on the same lines, and Union needs no tolerance.
//
// No corner moves by more than Tolerance and one rounding. Adjoin does not look
// for overlaps; see RelateLinedUp.
func Adjoin(shape Polygon, neighbours []Polygon) (Polygon, error) {
	var close []Polygon
	for _, q := range neighbours {
		if near(shape, q) {
			close = append(close, q)
		}
	}
	out, err := lineUp([]Polygon{shape}, close, nil)
	if err != nil {
		return Polygon{}, err
	}
	return out[0], nil
}

// Fit lines the parts of a subdivision up with the whole and with each other,
// and checks that they cover exactly the ground of the whole. The parts as
// given may be up to Tolerance off. The results are the shapes to keep.
//
// A new corner on a side is put on the line of that side, not on what earlier
// cuts have left of it. If a neighbour already has a corner on the same line
// within Tolerance, the new corner goes there, so that two cuts that are meant
// to meet do meet.
func Fit(whole Polygon, parts, neighbours []Polygon) ([]Polygon, error) {
	if len(parts) == 0 {
		return nil, fmt.Errorf("%w: there are no parts", ErrGap)
	}
	if err := checkSize(append([]Polygon{whole}, parts...)); err != nil {
		return nil, err
	}
	out, err := lineUp(parts, []Polygon{whole}, marks(whole, neighbours))
	if err == nil && balanced([]Polygon{whole}, out) {
		// Lining up adds the corners of the whole, and the limit is for the result.
		if err := checkSize(append([]Polygon{whole}, out...)); err != nil {
			return nil, err
		}
		return out, nil
	}
	// It failed. The rest only finds the clearest reason.
	if reason := CheckTiling(whole, parts); reason != nil {
		return nil, reason
	}
	if err == nil {
		err = invalid("the parts do not line up with the parcel closely enough")
	}
	return nil, err
}

// marks returns the corners that neighbours have on the lines of a parcel.
func marks(whole Polygon, neighbours []Polygon) []point {
	mine := map[line]bool{}
	for _, lines := range whole.lines {
		for _, l := range lines {
			mine[l] = true
		}
	}
	var out []point
	for _, q := range neighbours {
		if !near(whole, q) {
			continue
		}
		for i, r := range q.rings {
			for k := range r {
				if a, b := r.edge(k); mine[q.lines[i][k]] {
					out = append(out, a, b)
				}
			}
		}
	}
	return out
}

// wall is an edge of a parcel that is there already.
type wall struct {
	a, b point
	on   line
	s    scale // of the line
}

func (w wall) distance(p point) float64 { return w.s.distance(p, w.a, w.b) }

// target is a corner to which others may go, with the scale for distances to it.
type target struct {
	point
	s scale
}

func targetAt(p point) target { return target{p, scaleAt(p.Y)} }

type fitter struct {
	walls   []wall
	corners []target // the corners of the walls
	marks   []target // more places where a corner may go
}

// lineUp moves the shapes so that they share corners and lines with the fixed
// parcels, and corners with each other.
//
// Fitting the result again changes nothing, so an entry of the journal can be
// checked by fitting it again. The last round shows it: it finds the same
// corners again, and what it does depends on nothing but those corners and the
// fixed parcels. For this reason every wall and every place has its own scale.
// One scale for the whole shape would have to come from a corner that was sent,
// and lining up can move that corner or drop it.
func lineUp(shapes, fixed []Polygon, marks []point) ([]Polygon, error) {
	ref := shapes[0].rings[0][0] // only for whole turns of longitude
	var f fitter
	for _, p := range fixed {
		for i, r := range p.ringsNear(ref) {
			for k := range r {
				a, b := r.edge(k)
				f.walls = append(f.walls, wall{a, b, p.lines[i][k], p.lines[i][k].scale()})
				f.corners = append(f.corners, targetAt(a))
			}
		}
	}
	for _, m := range marks {
		f.marks = append(f.marks, targetAt(point{nearest(m.X, ref.X), m.Y}))
	}
	given := make([][]ring, len(shapes))
	for i, p := range shapes {
		given[i] = p.ringsNear(ref)
	}

	now := given
	for range 8 { // two rounds are normal: one to fit and one to see no change
		next, lines := f.round(now)
		if !slices.EqualFunc(next, now, equalRings) {
			now = next
			continue
		}
		out := make([]Polygon, len(shapes))
		for i, rings := range now {
			err := closeTo(given[i], rings)
			if err == nil {
				out[i], err = build(rings, lines[i])
			}
			if err != nil {
				return nil, fmt.Errorf("shape %d, lined up with the boundaries next to it: %w", i+1, err)
			}
		}
		return out, nil
	}
	return nil, invalid("the shape cannot be lined up with the boundaries next to it; a corner may be too sharp")
}

// round moves every corner once and then finds the line of every edge.
func (f *fitter) round(shapes [][]ring) ([][]ring, [][][]line) {
	seen := slices.Clone(f.corners)
	moved := make([][]ring, len(shapes))
	for i, rings := range shapes {
		for _, r := range rings {
			m := make(ring, len(r))
			for k, c := range r {
				// No corner can be drawn off a wall here. One that is within
				// Tolerance of a place on a wall has been pulled to it as well.
				q, ok := nearestOf(f.pull(c), seen, Tolerance)
				if !ok {
					seen = append(seen, targetAt(q))
				}
				m[k] = q
			}
			moved[i] = append(moved[i], m)
		}
	}
	lines := make([][][]line, len(shapes))
	for i, rings := range moved {
		for j, r := range rings {
			var full ring
			var on []line
			for k := range r {
				a, b := r.edge(k)
				stops := append(append([]point{a}, stops(a, b, seen, Tolerance)...), b)
				for n := range len(stops) - 1 {
					full, on = append(full, stops[n]), append(on, f.lineAt(stops[n], stops[n+1]))
				}
			}
			full, on = straighten(full, on)
			moved[i][j], lines[i] = full, append(lines[i], on)
		}
	}
	return moved, lines
}

// pull moves a corner that is within Tolerance of a wall to a place on it: to a
// corner if there is one, and otherwise to a place on the line.
func (f *fitter) pull(c point) point {
	for _, list := range [][]target{f.corners, f.marks} {
		if q, ok := nearestOf(c, list, Tolerance); ok {
			return q
		}
	}
	best, on := Tolerance, line{}
	for _, w := range f.walls {
		if d := w.distance(c); d < best {
			best, on = d, w.on
		}
	}
	if best == Tolerance {
		return c
	}
	return on.onto(c)
}

// lineAt returns the line of the wall that runs from a to b, or a new line if
// there is none. No edge gets an older line without both ends being on it.
func (f *fitter) lineAt(a, b point) line {
	for _, w := range f.walls {
		if w.distance(a) < Tolerance && w.distance(b) < Tolerance && w.on.has(a) && w.on.has(b) {
			return w.on
		}
	}
	return drawn(a, b)
}

// closeTo makes sure that lining up has not moved a boundary by more than
// Tolerance and one rounding.
func closeTo(given, now []ring) error {
	for i := range given {
		for _, pair := range [][2]ring{{given[i], now[i]}, {now[i], given[i]}} {
			for _, c := range pair[0] {
				s, ok := scaleAt(c.Y), false
				for k := range pair[1] {
					a, b := pair[1].edge(k)
					ok = ok || s.distance(c, a, b) <= Tolerance+onLine
				}
				if !ok {
					return invalid("the boundary near %v would have to move by more than %.0f mm", c, Tolerance*1000)
				}
			}
		}
	}
	return nil
}

// nearestOf returns the nearest of some places if it is within limit metres, and
// otherwise p itself.
func nearestOf(p point, places []target, limit float64) (point, bool) {
	best, bestDist := p, limit
	for _, c := range places {
		if d := c.s.distance(p, c.point, c.point); d < bestDist {
			best, bestDist = c.point, d
		}
	}
	return best, bestDist < limit
}

// stops returns the places that an edge passes within limit metres, in order.
func stops(a, b point, places []target, limit float64) []point {
	type stop struct {
		p     point
		along float64
	}
	var found []stop
	for _, c := range places {
		if c.point == a || c.point == b {
			continue
		}
		if d, along := c.s.project(c.point, a, b); d < limit {
			found = append(found, stop{c.point, along})
		}
	}
	slices.SortStableFunc(found, func(x, y stop) int { return cmp.Compare(x.along, y.along) })
	var out []point
	for _, t := range found {
		if !slices.Contains(out, t.p) {
			out = append(out, t.p)
		}
	}
	return out
}

// ringsNear returns a copy of the rings with longitudes near those of ref.
func (p Polygon) ringsNear(ref point) []ring {
	dx := nearest(p.rings[0][0].X, ref.X) - p.rings[0][0].X
	out := make([]ring, len(p.rings))
	for i, r := range p.rings {
		out[i] = make(ring, len(r))
		for k, c := range r {
			out[i][k] = point{c.X + dx, c.Y}
		}
	}
	return out
}

func equalRings(a, b []ring) bool {
	return slices.EqualFunc(a, b, func(r, q ring) bool { return slices.Equal(r, q) })
}
