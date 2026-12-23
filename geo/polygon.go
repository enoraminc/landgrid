// Package geo holds the geometry of land parcels: which shapes are valid,
// whether two of them claim the same ground, whether a set of them tiles
// another exactly, and how many square metres each one covers.
//
// Coordinates are WGS84 longitude and latitude, stored as whole
// nano-degrees (about 0.1 mm). Every yes-or-no question about crossing and
// containment is answered in exact integer arithmetic. Floating point is
// used only to measure distances against Tolerance and to compute areas.
//
// An edge is a straight line in longitude and latitude, as RFC 7946 defines
// it for GeoJSON, not a geodesic.
package geo

import (
	"errors"
	"fmt"
	"math"
)

const (
	// Tolerance is how far apart, in metres, two boundaries may be and still
	// count as the same boundary. Two surveys of one fence never agree to
	// the last digit, and a corner that sits part-way along a neighbour's
	// slanted edge cannot be written down exactly in decimal degrees. It is
	// used once, when a shape is lined up with those that are there already.
	Tolerance = 0.02

	// MinFeature is the smallest detail, in metres, that a parcel may have.
	// It must stay well above Tolerance, or snapping could fold a parcel
	// onto itself.
	MinFeature = 0.10

	// MaxVertices limits one polygon. Validation compares every corner with
	// every edge, so the cost grows with the square of this number.
	MaxVertices = 2000

	unitsPerDegree = 1_000_000_000
	halfTurn       = 180 * unitsPerDegree
	fullTurn       = 360 * unitsPerDegree
	maxLatitude    = 85
	maxExtent      = 1 * unitsPerDegree
)

// ErrInvalid is wrapped by every error about a shape that cannot be a parcel.
var ErrInvalid = errors.New("invalid polygon")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// point is a position in nano-degrees. X may pass 180 degrees so that a
// parcel across the antimeridian stays in one piece.
type point struct{ X, Y int64 }

func (p point) String() string {
	return fmt.Sprintf("[%.9f, %.9f]", wrapDegrees(p.X), float64(p.Y)/unitsPerDegree)
}

// ring is a closed loop of corners; the closing corner is not repeated.
type ring []point

func (r ring) edge(i int) (a, b point) { return r[i], r[(i+1)%len(r)] }

// Polygon is a valid parcel shape: one outer ring and any number of holes.
// It cannot be changed once made. The zero value is not a valid shape.
//
// The outer ring runs counterclockwise and holes run clockwise, so the
// parcel is always on the left of its boundary.
type Polygon struct {
	rings []ring
	lines [][]line // the line that each edge lies on
}

// New builds a polygon from closed rings of [longitude, latitude] pairs in
// degrees. The first ring is the outer boundary; the rest are holes.
func New(rings [][][2]float64) (Polygon, error) {
	if len(rings) == 0 {
		return Polygon{}, invalid("no rings")
	}
	total := 0
	for _, r := range rings {
		total += len(r)
	}
	if total > MaxVertices+len(rings) {
		return Polygon{}, invalid("%d positions; the limit is %d", total-len(rings), MaxVertices)
	}
	out := make([]ring, len(rings))
	for i, r := range rings {
		if len(r) < 4 {
			return Polygon{}, invalid("ring %d has %d positions; a closed ring needs at least 4", i, len(r))
		}
		if r[0] != r[len(r)-1] {
			return Polygon{}, invalid("ring %d is not closed: the last position must repeat the first", i)
		}
		for _, p := range r[:len(r)-1] {
			// Written so that NaN fails too.
			if !(math.Abs(p[0]) <= 180) || !(math.Abs(p[1]) <= maxLatitude) {
				return Polygon{}, invalid("position %v is outside longitude ±180 and latitude ±%d; "+
					"coordinates must be WGS84 degrees, longitude first", p, maxLatitude)
			}
			q := point{int64(math.Round(p[0] * unitsPerDegree)), int64(math.Round(p[1] * unitsPerDegree))}
			// Take the short way round from the previous corner, so a step
			// from 179.9 to -179.9 is 0.2 degrees and not 359.8.
			switch {
			case len(out[i]) > 0:
				q.X = nearest(q.X, out[i][len(out[i])-1].X)
			case i > 0:
				q.X = nearest(q.X, out[0][0].X)
			}
			out[i] = append(out[i], q)
		}
	}
	return fromRings(out)
}

// nearest moves x by whole turns until it is within half a turn of ref.
func nearest(x, ref int64) int64 {
	for x-ref > halfTurn {
		x -= fullTurn
	}
	for ref-x > halfTurn {
		x += fullTurn
	}
	return x
}

// fromRings checks the rings, fixes their direction and takes ownership. Every
// edge counts as a new line.
func fromRings(rings []ring) (Polygon, error) {
	b := boundsOf(rings[0])
	if b.maxX-b.minX > maxExtent || b.maxY-b.minY > maxExtent {
		return Polygon{}, invalid("a parcel may span at most %d degree in each direction", maxExtent/unitsPerDegree)
	}
	if shift := turnsToRange(b.minX); shift != 0 {
		for _, r := range rings {
			for i := range r {
				r[i].X += shift
			}
		}
		b.minX, b.maxX = b.minX+shift, b.maxX+shift
	}
	for i, r := range rings {
		h := boundsOf(r)
		if h.minX < b.minX || h.maxX > b.maxX || h.minY < b.minY || h.maxY > b.maxY {
			return Polygon{}, invalid("hole %d is not inside the outer ring", i)
		}
	}
	if err := checkRings(rings, scaleAt((b.minY+b.maxY)/2)); err != nil {
		return Polygon{}, err
	}
	for i, r := range rings {
		if (r.twiceArea() > 0) != (i == 0) {
			for a, z := 0, len(r)-1; a < z; a, z = a+1, z-1 {
				r[a], r[z] = r[z], r[a]
			}
		}
	}
	p := Polygon{rings, make([][]line, len(rings))}
	for i, r := range rings {
		for k := range r {
			a, b := r.edge(k)
			p.lines[i] = append(p.lines[i], drawn(a, b))
		}
	}
	return p, nil
}

// checkRings makes sure that no two edges cross, that nothing is finer than
// MinFeature, and that every hole is inside the outer ring and outside the
// other holes.
//
// The MinFeature rule does most of the work. A ring that touches itself, a
// spike, a doubled corner and a hole that touches the outer ring all bring a
// corner too close to an edge it does not belong to.
func checkRings(rings []ring, s scale) error {
	for i, r := range rings {
		for vi, v := range r {
			for j, o := range rings {
				for ei := range o {
					next := (ei + 1) % len(o)
					if i == j && (vi == ei || vi == next) {
						continue
					}
					if d := s.distance(v, o[ei], o[next]); d < MinFeature {
						return invalid("the boundary comes within %.0f mm of itself near %v; "+
							"the smallest detail allowed is %.0f mm", d*1000, v, MinFeature*1000)
					}
				}
			}
		}
		for j := i; j < len(rings); j++ {
			for a := range r {
				first := 0
				if i == j {
					first = a + 1
				}
				for b := first; b < len(rings[j]); b++ {
					p, q := r.edge(a)
					u, v := rings[j].edge(b)
					if cross(p, q, u, v) {
						return invalid("the boundary crosses itself near %v", p)
					}
				}
			}
		}
	}
	for i, r := range rings[1:] {
		if locate(r[0], r[0], rings[:1]) != inside {
			return invalid("hole %d is not inside the outer ring", i+1)
		}
		for j, o := range rings[1:] {
			if i != j && locate(r[0], r[0], []ring{o}) == inside {
				return invalid("hole %d is inside hole %d", i+1, j+1)
			}
		}
	}
	return nil
}

// twiceArea is twice the signed area in square nano-degrees: positive for a
// counterclockwise ring. Only its sign is used.
func (r ring) twiceArea() float64 {
	var sum float64
	for i := range r {
		a, b := r.edge(i)
		sum += float64(a.X-r[0].X)*float64(b.Y-r[0].Y) - float64(b.X-r[0].X)*float64(a.Y-r[0].Y)
	}
	return sum
}

type bounds struct{ minX, minY, maxX, maxY int64 }

func boundsOf(r ring) bounds {
	b := bounds{math.MaxInt64, math.MaxInt64, math.MinInt64, math.MinInt64}
	for _, p := range r {
		b.minX, b.maxX = min(b.minX, p.X), max(b.maxX, p.X)
		b.minY, b.maxY = min(b.minY, p.Y), max(b.maxY, p.Y)
	}
	return b
}

// turnsToRange returns the whole turns that bring x into [-180, 180).
func turnsToRange(x int64) int64 {
	switch {
	case x >= halfTurn:
		return -fullTurn
	case x < -halfTurn:
		return fullTurn
	}
	return 0
}

func wrapDegrees(x int64) float64 {
	if x > halfTurn {
		x -= fullTurn
	}
	return float64(x) / unitsPerDegree
}

// Rings returns the closed rings in degrees, longitude first, with the outer
// ring counterclockwise and holes clockwise. Longitudes are within ±180.
func (p Polygon) Rings() [][][2]float64 {
	out := make([][][2]float64, len(p.rings))
	for i, r := range p.rings {
		out[i] = make([][2]float64, 0, len(r)+1)
		for k := range len(r) + 1 {
			q := r[k%len(r)]
			out[i] = append(out[i], [2]float64{wrapDegrees(q.X), float64(q.Y) / unitsPerDegree})
		}
	}
	return out
}

// Vertices returns the number of corners in all rings.
func (p Polygon) Vertices() int {
	n := 0
	for _, r := range p.rings {
		n += len(r)
	}
	return n
}
