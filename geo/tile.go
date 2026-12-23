package geo

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
)

// Reasons that a set of parts does not tile a whole.
var (
	ErrPartsOverlap = errors.New("parts overlap")
	ErrOutside      = errors.New("part reaches outside the whole")
	ErrGap          = errors.New("parts leave a gap")
	ErrNotOnePiece  = errors.New("parcels do not join into one piece")
)

// MaxTileVertices limits the corners in one CheckTiling, Fit or Union call. For
// Fit it holds for the parts as given and for the parts as they are returned.
const MaxTileVertices = 4000

// boundarySum adds the boundaries of the parts and takes away the boundary
// of the whole. An edge walked once in each direction cancels out.
func boundarySum(parts [][]ring, whole []ring) map[edge]int {
	sum := map[edge]int{}
	add := func(rings []ring, n int) {
		for _, r := range rings {
			for i := range r {
				a, b := r.edge(i)
				e := edge{a, b}
				sum[e] += n
				sum[e.reversed()] -= n
			}
		}
	}
	for _, p := range parts {
		add(p, 1)
	}
	add(whole, -1)
	for e, n := range sum {
		if n == 0 {
			delete(sum, e)
		}
	}
	return sum
}

// CheckTiling returns nil if the parts cover the whole once boundaries within
// Tolerance are matched up: no gap, no overlap and nothing outside.
//
// It does not compare areas, because a gap and an overlap of equal size would
// cancel out. It uses the boundaries. Every parcel lies to the left of its
// boundary, so a line between two parts is walked once in each direction. If
// all of those cancel and what remains is exactly the boundary of the whole,
// then every spot in the whole is covered once and every spot outside is not
// covered at all.
func CheckTiling(whole Polygon, parts []Polygon) error {
	if len(parts) == 0 {
		return fmt.Errorf("%w: there are no parts", ErrGap)
	}
	all := append([]Polygon{whole}, parts...)
	if err := checkSize(all); err != nil {
		return err
	}
	noded := node(all, Tolerance)
	if len(boundarySum(noded[1:], noded[0])) == 0 {
		return nil
	}

	// It failed. The rest only finds the clearest reason.
	area := whole.AreaSqM()
	for i, p := range parts {
		for j := range i {
			if Relate(parts[j], p) == Overlap {
				return fmt.Errorf("%w: parts %d and %d", ErrPartsOverlap, j+1, i+1)
			}
		}
		if !Within(p, whole) {
			return fmt.Errorf("%w: part %d", ErrOutside, i+1)
		}
		area -= p.AreaSqM()
	}
	return fmt.Errorf("%w: about %.2f m² is not covered", ErrGap, math.Abs(area))
}

// Union joins parcels that share sides into one polygon. It fails if the
// result is not a single valid polygon. The parcels must have been lined up by
// Adjoin or Fit, because only edges on the same line can cancel out.
//
// Union makes the shape from the ledger of the parcels, so the ledger of the
// result is the same: see line. Nothing is rounded or moved. A corner that a
// cut put on a side is gone from the ledger when the pieces come back together.
func Union(parts []Polygon) (Polygon, error) {
	if len(parts) == 0 {
		return Polygon{}, fmt.Errorf("%w: there are no parcels", ErrNotOnePiece)
	}
	if err := checkSize(parts); err != nil {
		return Polygon{}, err
	}
	type step struct {
		to point
		on line
	}
	next := map[point]step{}
	var starts []point
	sum := ledger{}
	sum.add(parts, 1)
	done := map[line]bool{}
	for _, p := range parts { // in order, so the result is repeatable
		for _, l := range slices.Concat(p.lines...) {
			if done[l] {
				continue
			}
			done[l] = true
			edges, err := l.edges(sum[l])
			if err != nil {
				return Polygon{}, err
			}
			for _, e := range edges {
				if _, taken := next[e.a]; taken {
					return Polygon{}, fmt.Errorf("%w: the result touches itself at %v", ErrNotOnePiece, e.a)
				}
				next[e.a] = step{e.b, l}
				starts = append(starts, e.a)
			}
		}
	}

	var outer, holes []ring
	var outerLines, holeLines [][]line
	for _, start := range starts {
		var r ring
		var lines []line
		for p, x := start, start.X; ; {
			q, ok := next[p]
			if !ok {
				break
			}
			delete(next, p)
			r, lines = append(r, point{x, p.Y}), append(lines, q.on)
			p, x = q.to, nearest(q.to.X, x)
		}
		switch {
		case len(r) == 0:
		case r.twiceArea() > 0:
			outer, outerLines = append(outer, r), append(outerLines, lines)
		default:
			holes, holeLines = append(holes, r), append(holeLines, lines)
		}
	}
	if len(outer) != 1 {
		return Polygon{}, fmt.Errorf("%w: they form %d separate pieces", ErrNotOnePiece, len(outer))
	}
	for _, h := range holes {
		dx := nearest(h[0].X, outer[0][0].X) - h[0].X
		for k := range h {
			h[k].X += dx
		}
	}
	return build(append(outer, holes...), append(outerLines, holeLines...))
}

// edges turns a page of the ledger back into edges, as long as they can be.
func (l line) edges(page map[point]int) ([]edge, error) {
	var points []point
	for p, n := range page {
		if n != 0 {
			points = append(points, p)
		}
	}
	slices.SortFunc(points, func(p, q point) int {
		return cmp.Or(cmp.Compare(l.position(p), l.position(q)), cmp.Compare(p.X, q.X), cmp.Compare(p.Y, q.Y))
	})
	var out []edge
	forward := 0 // edges in the direction of the line minus edges against it
	for i, p := range points {
		forward -= page[p]
		switch forward {
		case 0:
		case 1:
			out = append(out, edge{p, points[i+1]})
		case -1:
			out = append(out, edge{points[i+1], p})
		default:
			return nil, ErrPartsOverlap // two parcels on the same side
		}
	}
	return out, nil
}

func checkSize(polys []Polygon) error {
	n := 0
	for _, p := range polys {
		n += p.Vertices()
	}
	if n > MaxTileVertices {
		return invalid("%d corners in one operation; the limit is %d", n, MaxTileVertices)
	}
	return nil
}
