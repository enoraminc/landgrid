package geo

import "math"

// The WGS84 ellipsoid.
const (
	semiMajor  = 6378137.0
	flattening = 1 / 298.257223563
	ecc2       = flattening * (2 - flattening)
	radPerUnit = math.Pi / halfTurn
)

var ecc = math.Sqrt(ecc2)

// stripArea is the area on the ellipsoid between the equator and a latitude,
// per radian of longitude, in square metres. It is the standard closed form
// behind the authalic latitude.
func stripArea(phi float64) float64 {
	sin := math.Sin(phi)
	return semiMajor * semiMajor * (1 - ecc2) / 2 *
		(sin/(1-ecc2*sin*sin) + math.Atanh(ecc*sin)/ecc)
}

// Four-point Gauss-Legendre rule on [0, 1].
var gauss = [4][2]float64{
	{0.06943184420297371, 0.17392742256872693},
	{0.33000947820757187, 0.32607257743127307},
	{0.66999052179242813, 0.32607257743127307},
	{0.93056815579702629, 0.17392742256872693},
}

// AreaSqM returns the area in square metres on the WGS84 ellipsoid.
//
// By Green's theorem the area inside a boundary is the integral of
// -stripArea(latitude) over longitude along it. Holes run the other way
// round, so they subtract themselves. Because the integral follows each edge
// exactly as a straight line in degrees, a corner added part-way along an
// edge does not change the area, and the parts of a subdivided parcel add up.
func (p Polygon) AreaSqM() float64 {
	if len(p.rings) == 0 {
		return 0
	}
	base := stripArea(float64(p.rings[0][0].Y) * radPerUnit) // keeps the terms small
	var sum float64
	for _, r := range p.rings {
		for i := range r {
			a, b := r.edge(i)
			var mean float64
			for _, g := range gauss {
				mean += g[1] * (stripArea((float64(a.Y)+g[0]*float64(b.Y-a.Y))*radPerUnit) - base)
			}
			sum -= mean * float64(b.X-a.X) * radPerUnit
		}
	}
	return sum
}
