package geo

import (
	"cmp"
	"slices"
)

// Relation is how two parcels lie relative to each other.
type Relation int

const (
	// Apart means that they share nothing.
	Apart Relation = iota
	// Corner means that they meet only at single points.
	Corner
	// Side means that they share a length of boundary and no ground.
	Side
	// Overlap means that some ground is inside both.
	Overlap
)

func (r Relation) String() string {
	return [...]string{"apart", "corner", "side", "overlap"}[r]
}

// Relate compares two parcels. Boundaries are matched up within Tolerance
// first, and ground is shared if there is an overlap after that.
//
// Tolerance is therefore the reach of one match and not an exact limit on
// depth. Both boundaries can move towards each other, so an overlap that is
// a little deeper can still count as a shared side. For shapes that have been
// lined up there is RelateLinedUp, which is stricter.
func Relate(a, b Polygon) Relation { return relate(a, b, Tolerance) }

// RelateLinedUp compares two shapes that Adjoin, Fit or Union returned. Their
// shared sides are on the same lines, so they differ only by rounding, and
// nothing more is matched up. Two parcels with a sharp corner between them can
// be within Tolerance of each other in places where they share nothing.
func RelateLinedUp(a, b Polygon) Relation { return relate(a, b, 3*onLine) }

func relate(a, b Polygon, limit float64) Relation {
	if !near(a, b) {
		return Apart
	}
	// Close to the tolerance, matching depends on which shape comes first, so
	// the order may not depend on the caller.
	if slices.CompareFunc(a.rings, b.rings, compareRings) > 0 {
		a, b = b, a
	}
	c := compare(a, b, limit)
	switch {
	case c.crosses, c.aInB, c.bInA, c.sameSide:
		return Overlap
	case c.oppositeSide:
		return Side
	case c.corner:
		return Corner
	}
	return Apart
}

// Within reports whether all of a is inside b, where touching b's boundary
// from the inside is allowed.
func Within(a, b Polygon) bool {
	if !near(a, b) {
		return false
	}
	c := compare(a, b, Tolerance)
	return !c.crosses && !c.aOutB && !c.bInA && !c.oppositeSide
}

func compareRings(r, q ring) int {
	return slices.CompareFunc(r, q, func(a, b point) int {
		return cmp.Or(cmp.Compare(a.X, b.X), cmp.Compare(a.Y, b.Y))
	})
}

// near is a quick test on bounding boxes.
func near(a, b Polygon) bool {
	p, q := boundsOf(a.rings[0]), boundsOf(b.rings[0])
	shift := nearest(q.minX, p.minX) - q.minX
	const slack = 10_000 // nano-degrees: over 9 cm even at 85 degrees of latitude
	return p.minX-slack <= q.maxX+shift && q.minX+shift-slack <= p.maxX &&
		p.minY-slack <= q.maxY && q.minY-slack <= p.maxY
}

// comparison records what the two boundaries do. After node, every edge is
// either shared by both boundaries or touches the other one only at its ends.
//
// That is enough to decide overlap completely. If no part of either boundary
// is inside the other parcel, then each interior is uncut by the other
// boundary, so the two interiors are either equal or have nothing in common.
// If they are equal, they share edges with the interior on the same side.
type comparison struct {
	crosses      bool // two edges cross
	aInB, aOutB  bool // part of a's boundary is inside, or outside, b
	bInA         bool // part of b's boundary is inside a
	sameSide     bool // a shared edge with both parcels on the same side
	oppositeSide bool // a shared edge with the parcels on either side of it
	corner       bool // a shared corner
}

func compare(a, b Polygon, limit float64) comparison {
	var c comparison
	noded := node([]Polygon{a, b}, limit)
	ra, rb := noded[0], noded[1]
	inA, inB := edgeSet(ra), edgeSet(rb)

	corners := map[point]bool{}
	var restB []edge
	for e := range inB {
		corners[e.a] = true
		if inA[e] || inA[e.reversed()] {
			continue
		}
		restB = append(restB, e)
		c.bInA = c.bInA || locate(e.a, e.b, ra) == inside
	}
	for e := range inA {
		c.corner = c.corner || corners[e.a]
		switch {
		case inB[e]:
			c.sameSide = true
			continue
		case inB[e.reversed()]:
			c.oppositeSide = true
			continue
		}
		switch locate(e.a, e.b, rb) {
		case inside:
			c.aInB = true
		case outside:
			c.aOutB = true
		}
		for _, f := range restB {
			c.crosses = c.crosses || cross(e.a, e.b, f.a, f.b)
		}
	}
	return c
}
