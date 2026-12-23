package geo

type edge struct{ a, b point }

func (e edge) reversed() edge { return edge{e.b, e.a} }

// node rewrites the boundaries of several polygons so that pieces that are the
// same within limit metres become the same sequence of corners. Corners that
// are close together become one corner, and an edge that passes close to a
// corner gets that corner inserted. Afterwards a shared boundary is a set of
// equal edges, and exact arithmetic can answer the rest.
//
// The result is only for comparing. No shape is ever made from it.
func node(polys []Polygon, limit float64) [][]ring {
	ref := polys[0].rings[0][0]
	s := scaleAt(ref.Y)

	var corners []target
	snap := func(p point) point {
		q, ok := nearestOf(p, corners, limit)
		if !ok {
			corners = append(corners, target{p, s})
		}
		return q
	}

	out := make([][]ring, len(polys))
	for i, p := range polys {
		out[i] = p.ringsNear(ref)
		for _, r := range out[i] {
			for k := range r {
				r[k] = snap(r[k])
			}
		}
	}
	for _, rings := range out {
		for i, r := range rings {
			var full ring
			for k := range r {
				a, b := r.edge(k)
				full = append(append(full, a), stops(a, b, corners, limit)...)
			}
			rings[i] = full
		}
	}
	return out
}

func edgeSet(rings []ring) map[edge]bool {
	set := map[edge]bool{}
	for _, r := range rings {
		for i := range r {
			a, b := r.edge(i)
			set[edge{a, b}] = true
		}
	}
	return set
}
