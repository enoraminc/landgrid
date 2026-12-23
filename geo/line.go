package geo

import "math"

// A line is a straight piece of boundary as it was first drawn: by the
// registration of a parcel, or by the cut that divided one. Every edge of a
// Polygon names the line that it lies on. A line never changes, and an edge
// that is cut or joined with another keeps it.
//
// Lines are what keeps errors from adding up. Two rules hold for every shape
// that the package makes:
//
//  1. Both ends of an edge are within onLine of its line. See lineAt.
//  2. A subdivision or a merge balances. Enter every end at which an edge
//     arrives as +1 and every end from which it leaves as -1, on the page of
//     its line. Then each page has the same sums for the parcels that were
//     used up as for the parcels that were made. See ledger.
//
// It follows that no number of subdivisions and merges can move ground, except
// within onLine of a line. Take a spot that is farther than onLine from every
// line in use, and look from there at a point that walks once round a parcel.
// The view turns by one full turn if the spot is in the parcel and by nothing
// if it is not. All places within onLine of one line form a convex area, and
// the spot is outside of it. So each place in that area has one direction as
// seen from the spot, and what an edge adds to the turn is the direction of its
// end minus that of its start. The full turns of all parcels together are
// therefore a sum over the ledger, and by rule 2 no change alters it. The spot
// is covered exactly as often as it was before the first change.
//
// Neither rule measures from the result of an earlier change, so the bound is
// the same after any number of them.
type line edge

// onLine is how far, in metres, an edge may be from its line. Rounding to
// whole nano-degrees moves a corner by up to 0.079 mm.
const onLine = 0.0001

// drawn is the line of a new edge. Both directions of an edge, and both ways
// to write a longitude, give the same line.
func drawn(a, b point) line {
	if a.X > b.X || a.X == b.X && a.Y > b.Y {
		a, b = b, a
	}
	dx := wrap(a.X) - a.X
	return line{point{a.X + dx, a.Y}, point{b.X + dx, b.Y}}
}

// wrap returns the longitude in the range from -180 to 180 degrees.
func wrap(x int64) int64 {
	x = nearest(x, 0)
	if x == halfTurn {
		return -halfTurn
	}
	return x
}

// scale is the scale for distances to the line. It belongs to the line, so an
// answer does not depend on who asks.
func (l line) scale() scale { return scaleAt(l.a.Y) }

// has reports whether p is on the line.
func (l line) has(p point) bool {
	p.X = nearest(p.X, l.a.X)
	return l.scale().distance(p, l.a, l.b) <= onLine
}

// onto returns the place on the line for a corner that is to lie on it. A
// corner that is there already stays where it is.
func (l line) onto(p point) point {
	if l.has(p) {
		return p
	}
	q := point{nearest(p.X, l.a.X), p.Y}
	_, along := l.scale().project(q, l.a, l.b)
	return point{
		l.a.X + int64(math.Round(float64(along*float64(l.b.X-l.a.X)))) + p.X - q.X,
		l.a.Y + int64(math.Round(float64(along*float64(l.b.Y-l.a.Y)))),
	}
}

// position orders the points of a line. It is exact.
func (l line) position(p point) int64 {
	return (nearest(p.X, l.a.X)-l.a.X)*(l.b.X-l.a.X) + (p.Y-l.a.Y)*(l.b.Y-l.a.Y)
}

// A ledger has a page for every line. On it, each point has the number of
// edges that arrive there minus the number that leave.
type ledger map[line]map[point]int

func (l ledger) add(polys []Polygon, n int) {
	for _, p := range polys {
		for i, r := range p.rings {
			for k := range r {
				a, b := r.edge(k)
				page := l[p.lines[i][k]]
				if page == nil {
					page = map[point]int{}
					l[p.lines[i][k]] = page
				}
				page[point{wrap(a.X), a.Y}] -= n
				page[point{wrap(b.X), b.Y}] += n
			}
		}
	}
}

// balanced reports whether two sets of parcels have the same ledger.
func balanced(before, after []Polygon) bool {
	l := ledger{}
	l.add(before, 1)
	l.add(after, -1)
	for _, page := range l {
		for _, n := range page {
			if n != 0 {
				return false
			}
		}
	}
	return true
}

// straighten leaves out the corners between two pieces of the same line. The
// ledger does not change.
func straighten(r ring, lines []line) (ring, []line) {
	var corners ring
	var kept []line
	for i, c := range r {
		if lines[i] != lines[(i+len(r)-1)%len(r)] {
			corners, kept = append(corners, c), append(kept, lines[i])
		}
	}
	return corners, kept
}

// build makes a polygon whose edges lie on the given lines. Every shape that is
// to be stored comes from here, so it has the same limits as one that is read.
func build(rings []ring, lines [][]line) (Polygon, error) {
	if n := (Polygon{rings: rings}).Vertices(); n > MaxVertices {
		return Polygon{}, invalid("%d corners; the limit is %d", n, MaxVertices)
	}
	p, err := fromRings(rings)
	if err != nil {
		return Polygon{}, err
	}
	p.lines = lines
	return p, nil
}
