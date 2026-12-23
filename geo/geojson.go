package geo

import "encoding/json"

// MarshalJSON writes an RFC 7946 Polygon.
//
// A parcel across the antimeridian is written as one polygon whose longitudes
// jump from near 180 to near -180, which is also the form that New reads.
// RFC 7946 recommends cutting such a shape in two instead.
func (p Polygon) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Type        string         `json:"type"`
		Coordinates [][][2]float64 `json:"coordinates"`
	}{"Polygon", p.Rings()})
}

// UnmarshalJSON reads an RFC 7946 Polygon and validates it. Heights are
// ignored. Any other geometry type, and any "crs" member, is refused:
// RFC 7946 allows only WGS84, and guessing would put land in the wrong place.
func (p *Polygon) UnmarshalJSON(data []byte) error {
	var in struct {
		Type        string          `json:"type"`
		CRS         json.RawMessage `json:"crs"`
		Coordinates json.RawMessage `json:"coordinates"`
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return invalid("%v", err)
	}
	if in.Type != "Polygon" {
		return invalid("geometry type is %q; only a GeoJSON Polygon is accepted", in.Type)
	}
	if in.CRS != nil {
		return invalid(`the "crs" member is not supported; convert to WGS84 longitude and latitude first`)
	}
	var coords [][][]float64
	if err := json.Unmarshal(in.Coordinates, &coords); err != nil {
		return invalid("%v", err)
	}
	rings := make([][][2]float64, len(coords))
	for i, r := range coords {
		rings[i] = make([][2]float64, len(r))
		for k, pos := range r {
			if len(pos) < 2 {
				return invalid("a position needs a longitude and a latitude")
			}
			rings[i][k] = [2]float64{pos[0], pos[1]}
		}
	}
	q, err := New(rings)
	if err != nil {
		return err
	}
	*p = q
	return nil
}
