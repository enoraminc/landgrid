package geo

import (
	"math"
	"math/bits"
)

// turn tells which side of the line a→b the point c is on: +1 left, -1
// right, 0 exactly on it. The products need up to 80 bits, so they are
// compared as 128-bit integers and nothing is ever rounded.
func turn(a, b, c point) int {
	h1, l1 := mul128(b.X-a.X, c.Y-a.Y)
	h2, l2 := mul128(b.Y-a.Y, c.X-a.X)
	switch {
	case h1 > h2 || h1 == h2 && l1 > l2:
		return 1
	case h1 < h2 || l1 < l2:
		return -1
	}
	return 0
}

func mul128(a, b int64) (hi int64, lo uint64) {
	h, lo := bits.Mul64(uint64(a), uint64(b))
	hi = int64(h)
	if a < 0 {
		hi -= b
	}
	if b < 0 {
		hi -= a
	}
	return hi, lo
}

// cross reports whether two edges cross at a point inside both. Edges that
// only touch, or that run along each other, do not cross.
func cross(a, b, c, d point) bool {
	if max(a.X, b.X) < min(c.X, d.X) || max(c.X, d.X) < min(a.X, b.X) ||
		max(a.Y, b.Y) < min(c.Y, d.Y) || max(c.Y, d.Y) < min(a.Y, b.Y) {
		return false
	}
	return turn(a, b, c)*turn(a, b, d) < 0 && turn(c, d, a)*turn(c, d, b) < 0
}

type place int

const (
	outside place = iota
	inside
	onEdge
)

// locate says where the midpoint of a and b lies relative to the rings.
// Coordinates are doubled so that the midpoint is a whole number.
func locate(a, b point, rings []ring) place {
	p := point{a.X + b.X, a.Y + b.Y}
	in := false
	for _, r := range rings {
		for i := range r {
			u, v := r.edge(i)
			u, v = point{2 * u.X, 2 * u.Y}, point{2 * v.X, 2 * v.Y}
			side := turn(u, v, p)
			if side == 0 && min(u.X, v.X) <= p.X && p.X <= max(u.X, v.X) &&
				min(u.Y, v.Y) <= p.Y && p.Y <= max(u.Y, v.Y) {
				return onEdge
			}
			if (u.Y > p.Y) != (v.Y > p.Y) && (side > 0) == (v.Y > u.Y) {
				in = !in
			}
		}
	}
	if in {
		return inside
	}
	return outside
}

// scale turns nano-degrees into metres around one latitude. A parcel spans
// at most one degree, so one pair of factors is good enough for comparing a
// distance with Tolerance. It is not good enough for giving the same answer
// twice: a distance near a limit can be on either side of it, depending on the
// latitude. Where the answer must be repeatable, each place has its own scale.
type scale struct{ x, y float64 }

func scaleAt(lat int64) scale {
	phi := float64(lat) * radPerUnit
	sin := math.Sin(phi)
	w := 1 - float64(ecc2*sin*sin)
	n := semiMajor / math.Sqrt(w)
	return scale{
		x: n * math.Cos(phi) * radPerUnit,
		y: n * (1 - ecc2) / w * radPerUnit,
	}
}

// distance is the distance in metres from p to the segment ab.
func (s scale) distance(p, a, b point) float64 {
	d, _ := s.project(p, a, b)
	return d
}

// project also returns how far along ab, from 0 to 1, the nearest point is.
//
// The float64 conversions around products are deliberate. Without them Go may
// fuse a multiply and an add on some processors, and two machines could then
// disagree about a corner that is exactly at the tolerance.
func (s scale) project(p, a, b point) (dist, along float64) {
	px, py := float64(p.X-a.X)*s.x, float64(p.Y-a.Y)*s.y
	bx, by := float64(b.X-a.X)*s.x, float64(b.Y-a.Y)*s.y
	if l := float64(bx*bx) + float64(by*by); l > 0 {
		along = min(1, max(0, (float64(px*bx)+float64(py*by))/l))
	}
	dx, dy := px-float64(along*bx), py-float64(along*by)
	return math.Sqrt(float64(dx*dx) + float64(dy*dy)), along
}
