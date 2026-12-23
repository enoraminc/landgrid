# landgrid

A small land parcel register in Go that never lets two parcels claim the same
ground. If a new survey is within 2 cm of a registered boundary, the two count
as the same fence, and the older one holds. It checks shapes with exact integer
geometry, keeps every change in a hash-linked journal, and needs a second person
to approve a change of owner. It uses only the Go standard library.

![The demo map. A claim across two parcels is hatched in red and refused.](docs/map.png)

## Run it

You need Go 1.26 or later.

```sh
go run ./cmd/landgrid demo                       # the run shown below
go run ./cmd/landgrid serve                      # map page at http://127.0.0.1:8080
go run ./cmd/landgrid serve -journal land.jsonl  # the same, kept in a file
go run ./cmd/landgrid verify land.jsonl          # check a journal file
go test ./...
```

```text
Ann registers two parcels for Oak Farm that share a fence
  P-0001  8762.31 m²
  P-0002  8762.31 m²
Bob claims ground across both
  refused: the ground is already claimed by parcel P-0001
Ann divides P-0002 but leaves out a strip
  refused: parts leave a gap: about 876.23 m² is not covered
Ann divides P-0002 into two parts that fit
  P-0003  4381.16 m²
  P-0004  4381.16 m²
Ann asks to transfer P-0004 to Elm Farm and tries to approve it herself
  refused: the person who asked for a transfer may not approve it
Bob approves it
Ann merges P-0001 and P-0003

Active parcels
  P-0004  Elm Farm  deed 202   4381.16 m²  from [P-0002]
  P-0005  Oak Farm  deed 103  13143.47 m²  from [P-0001 P-0003]

Journal
  1  register          ann  [] → [P-0001]
  2  register          ann  [] → [P-0002]
  3  subdivide         ann  [P-0002] → [P-0003 P-0004]
  4  request-transfer  ann  T-0001
  5  approve-transfer  bob  T-0001
  6  merge             ann  [P-0001 P-0003] → [P-0005]
```

## How it is built

| Folder | What it does |
| --- | --- |
| `geo` | Shapes: validity, overlap, tiling, joining, area, GeoJSON |
| `registry` | Parcels, transfers and the journal |
| `internal/web` | JSON API and the map page |
| `cmd/landgrid` | Command line |

**Overlap.** Coordinates are whole nano-degrees, about 0.1 mm. A new shape that
comes within 2 cm of a registered boundary is first lined up with it: it takes
over the older line and its corners. The registered parcels do not move. After
that, every question about crossing and containment is answered in 128-bit
integers. L shapes, holes and shared edges at any angle get a definite answer.

**Subdivision.** The parts are lined up with the parcel in the same way, within
2 cm. Comparing areas is not enough to check them, because a gap can hide behind
an overlap of the same size. Instead, each parcel lies to the left of its own
boundary. In a correct subdivision every inner line is therefore walked once in
each direction and cancels out, and what is left is exactly the boundary of the
original parcel. That one check rules out gaps, overlaps and spills. Merging
uses the same sum to work out the new shape.

**No creeping.** A tolerance is harmless once and dangerous when it adds up: 300
subdivisions that are each 2 cm off would move a fence by 6 m. So the 2 cm are
used only once, when a shape comes in. From then on:

- Every side belongs to a line, which is fixed on the day it is first drawn, by
  a registration or by a cut. A side always stays within 0.1 mm of its line,
  because coordinates are whole numbers.
- The register keeps books for every line: where sides begin and where they end.
  A subdivision or a merge must leave these books exactly as they were. A merge
  has no tolerance and moves no corner.

So there is nothing that could add up. After any number of subdivisions and
merges, a side is at most 0.2 mm from where it was registered: 0.1 mm for the
side then and 0.1 mm for the side now. Along a cut that is still there, two parts
may leave a sliver of at most 0.2 mm. Merging all parts of a parcel gives
exactly the registered corners again.

The proof is short and is in [`geo/line.go`](geo/line.go). The tests try to break
it: up to 700 cuts along one side, with corners inside and outside of it, thin
wedges that try to take the place of a side, and thousands of random changes.
They compare the ground of each owner with what was registered, using separate
arithmetic. Every new shape is also compared with all other active parcels.

**Area.** Computed on the WGS84 ellipsoid, not a sphere. The tests compare it
with a separate numerical integration and with the published surface area of
the ellipsoid.

**Journal.** The state is only ever the result of replaying the journal. Each
entry carries the hash of the one before it. Opening a file runs every entry
through the same rules as a live request, so a file with an overlap is refused
even if someone has recomputed the hashes. The other way round, a request that
was accepted must always be readable. So before an entry is written, its finished
line is read back in the same way as from a file, against the current state. If
the result is not exactly the same entry, the request is refused and nothing is
written. One lock covers each check and the
change that follows it. If a crash cut off the last entry, what is left of it is
moved to a file beside the journal, and `serve` says so. A file that is not a
journal is refused and left as it was. So is a journal whose line ends a Windows
program has changed to CR LF.

## The API

Shapes are GeoJSON polygons, and `by` names the person who acts.

| Request | Body |
| --- | --- |
| `POST /api/parcels` | `by`, `owner`, `title`, `shape` |
| `POST /api/parcels/{id}/subdivide` | `by`, `parts` |
| `POST /api/merge` | `by`, `ids`, `title` |
| `POST /api/parcels/{id}/transfer` | `by`, `owner`, `title` |
| `POST /api/transfers/{id}/approve` | `by` |
| `POST /api/transfers/{id}/reject` | `by`, `reason` |
| `GET /api/parcels`, `/api/parcels/{id}`, `/api/transfers`, `/api/journal` | |
| `GET /api/parcels/{id}/neighbours`, `/api/parcels/{id}/history` | |

## Limits

This is a demonstration of the engine. It is not a legal land register.

Geometry:

- **Tolerance.** Where two surveys of a fence differ by less than 2 cm, the
  register keeps the older one, so a parcel can be stored up to 2 cm from what
  was sent. If more would be needed, the claim is refused. The answer has the
  shape as it is stored, and later claims are judged by that. The tolerance is
  not for gaps: a gap of more than 2 cm between two surveys stays, and the two
  parcels cannot be merged across it.
- **Rounding.** Two stored parcels may overlap by rounding, by less than 2 mm. A
  cut can be stored up to 2 cm from where it was asked for, because it is lined
  up in the same way with the parcel, the other parts and the corners that
  neighbours have on the same sides.
- **Decimals.** Give coordinates with at least 7 decimals. With 6 (about 11 cm),
  a corner part-way along a neighbour's slanted edge is often too far off. The
  claim is then refused, or it leaves a gap.
- **Very large shapes.** Distances along one line use one scale for degrees. For
  a parcel that spans a large part of a degree, the limits in millimetres are
  therefore only approximate. That they do not add up is still exact.
- **Detail.** A shape may not have detail finer than 10 cm. This is checked after
  it has been lined up, so a corner 2 to 10 cm from the end of a neighbour's side
  is refused. For the same reason a merge of some of the parts can be
  refused, for example if their cuts end 5 cm apart. Merging all parts works, if
  they have at most 4,000 corners together.
  A ring that touches itself, or a hole that touches the outer edge, is refused,
  although some GIS tools allow both.
- **Thin cuts.** After a very thin wedge has been cut off along a side, a
  claim along that side can be refused as an overlap, although it was accepted
  before the cut. No ground is lost.
- **Coordinates.** Only WGS84 longitude and latitude. Projected coordinates are
  refused, not converted. Swapped longitude and latitude cannot be detected
  when both are in range. WGS84 is treated as fixed, so drift of the
  continents, a few centimetres a year, is ignored.
- **Edges.** An edge is a straight line in degrees, as GeoJSON defines it, and
  not the shortest line over the ground. For edges of ordinary parcel length
  the two are practically the same.
- **Size.** At most 1 degree across, 2,000 corners, and within 85 degrees of
  the equator. One polygon per parcel, flat, with no floors or heights.
- **Corners in one operation.** At most 4,000. In a subdivision the parcel and
  its parts are counted together, and the parts take over the corners of the
  parcel, so a parcel with almost 2,000 corners cannot be divided. All limits
  hold for the shapes as they are stored, so a merge whose result would have more
  than 2,000 corners is refused.
- **Antimeridian.** Parcels across it work. They are written as one polygon
  whose longitudes jump from 180 to -180. RFC 7946 recommends cutting such a
  polygon in two, so some map tools will draw it wrongly.

Register:

- **No sign-in.** The name in `by` is taken as given, so the two-person rule
  only means something behind a system that knows who is calling. The server
  listens on 127.0.0.1 only and refuses requests from other web sites.
- **The journal** shows that an entry was changed, removed or moved. It cannot
  show that entries were cut from the end or that the whole file was written
  again. For that, keep the head hash that `verify` prints in another place.
- **Scale.** One process per journal file, and everything is held in memory.
  There is no spatial index: each new shape is compared with the bounding box
  of every parcel.
- **Approval** covers transfers only. Subdivisions and merges take effect at
  once, and anyone can divide or merge anyone's parcels. The register does not
  check that `by` has anything to do with the owner.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
