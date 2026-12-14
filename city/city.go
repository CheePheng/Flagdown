// Package city holds the road graph of Johor Bahru and Singapore: where the
// roads are, which way they run, how long each takes to drive, and the
// shortest-path searches the dispatcher runs on them.
//
// Map data © OpenStreetMap contributors, under the Open Database License.
// tools/mapbuild turns it into data/jbsg.city, which is embedded here.
package city

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

//go:embed data/jbsg.city
var jbsg []byte

// Default returns the embedded road graph of Johor Bahru and Singapore.
func Default() *City {
	c, err := Decode(jbsg)
	if err != nil {
		panic("city: embedded map: " + err.Error())
	}
	return c
}

// Class is the kind of road.
type Class uint8

const (
	Motorway Class = iota
	Trunk
	Primary
	Secondary
	Tertiary
	Link // slip roads of every class
	NumClasses
)

// typicalKmh is the average speed on each class of road, junctions and
// traffic lights included, when nothing unusual is happening.
var typicalKmh = [NumClasses]int64{75, 55, 40, 34, 30, 35}

// Point is a position in decimetres east (X) and north (Y) of the map's centre.
type Point struct{ X, Y int32 }

// Segment is a piece of road between two junctions.
type Segment struct {
	A, B       int32   // junctions at each end
	Class      Class   //
	OneWay     bool    // drivable only from A to B
	Border     bool    // crosses the Strait of Johor (the Causeway or the Second Link)
	NearBorder bool    // within 800 m of a crossing: jams there when the border does
	Length     int32   // decimetres
	Shape      []Point // A, the bends, B
	cum        []int32 // distance along Shape at each point
}

// Edge is one direction of a segment: edge e drives segment e/2, from A to B
// when e is even and from B to A when it is odd.
type Edge = int32

// Inf is the travel time of a place out of reach.
const Inf = math.MaxInt32

// City is the road graph.
type City struct {
	Lat0, Lon0 float64 // the map's centre
	Nodes      []Point
	Segs       []Segment
	// Side tells which side of the strait a junction is on: 0 Johor Bahru, 1 Singapore.
	Side     []uint8
	outStart []int32
	out      []Edge
	inStart  []int32
	in       []Edge
	grid     grid
}

// Seg returns the segment an edge drives along.
func (c *City) Seg(e Edge) *Segment { return &c.Segs[e>>1] }

// From returns the junction an edge starts at.
func (c *City) From(e Edge) int32 {
	if s := &c.Segs[e>>1]; e&1 == 0 {
		return s.A
	} else {
		return s.B
	}
}

// To returns the junction an edge ends at.
func (c *City) To(e Edge) int32 {
	if s := &c.Segs[e>>1]; e&1 == 0 {
		return s.B
	} else {
		return s.A
	}
}

// Out returns the edges leaving junction n.
func (c *City) Out(n int32) []Edge { return c.out[c.outStart[n]:c.outStart[n+1]] }

// In returns the edges arriving at junction n.
func (c *City) In(n int32) []Edge { return c.in[c.inStart[n]:c.inStart[n+1]] }

type reader struct {
	r   *bytes.Reader
	err error
}

func (r *reader) u() uint64 {
	if r.err != nil {
		return 0
	}
	v, err := binary.ReadUvarint(r.r)
	r.err = err
	return v
}

func (r *reader) s() int64 {
	if r.err != nil {
		return 0
	}
	v, err := binary.ReadVarint(r.r)
	r.err = err
	return v
}

func (r *reader) b() byte {
	if r.err != nil {
		return 0
	}
	v, err := r.r.ReadByte()
	r.err = err
	return v
}

// Decode reads a road graph written by tools/mapbuild.
func Decode(data []byte) (*City, error) {
	if len(data) < 4 || string(data[:4]) != "FLGD" {
		return nil, errors.New("not a Flagdown road file")
	}
	r := &reader{r: bytes.NewReader(data[4:])}
	if v := r.u(); v != 1 {
		return nil, fmt.Errorf("road file version %d, want 1", v)
	}
	var origin [2]float64
	if err := binary.Read(r.r, binary.LittleEndian, &origin); err != nil {
		return nil, err
	}
	c := &City{Lat0: origin[0], Lon0: origin[1]}
	// Every count is checked against the file's size before anything is
	// allocated, so a damaged file fails instead of exhausting memory.
	size := uint64(len(data))
	n := r.u()
	if n == 0 || n > size {
		return nil, fmt.Errorf("road file has %d junctions", n)
	}
	c.Nodes = make([]Point, n)
	var x, y int64
	for i := range c.Nodes {
		x += r.s()
		y += r.s()
		c.Nodes[i] = Point{int32(x), int32(y)}
	}
	m := r.u()
	if m == 0 || m > size {
		return nil, fmt.Errorf("road file has %d road pieces", m)
	}
	c.Segs = make([]Segment, m)
	for i := range c.Segs {
		a, b := r.u(), r.u()
		class, flags := r.b(), r.b()
		length, k := r.u(), r.u()
		if r.err != nil {
			break
		}
		if a >= n || b >= n || a == b || Class(class) >= NumClasses || length == 0 || length > 1<<30 || k > size {
			return nil, fmt.Errorf("road piece %d is malformed", i)
		}
		s := Segment{A: int32(a), B: int32(b), Class: Class(class), OneWay: flags&1 != 0, Border: flags&2 != 0, Length: int32(length)}
		s.Shape = make([]Point, 0, k+2)
		s.Shape = append(s.Shape, c.Nodes[a])
		px, py := int64(c.Nodes[a].X), int64(c.Nodes[a].Y)
		for j := uint64(0); j < k; j++ {
			px += r.s()
			py += r.s()
			s.Shape = append(s.Shape, Point{int32(px), int32(py)})
		}
		s.Shape = append(s.Shape, c.Nodes[b])
		s.cum = make([]int32, len(s.Shape))
		for j := 1; j < len(s.Shape); j++ {
			s.cum[j] = s.cum[j-1] + int32(math.Round(dist(s.Shape[j], s.Shape[j-1])))
		}
		c.Segs[i] = s
	}
	if r.err != nil {
		if r.err == io.EOF {
			r.err = io.ErrUnexpectedEOF
		}
		return nil, r.err
	}
	// The grid behind Nearest has a cell every 500 m across the whole map, so a
	// damaged file that puts a junction thousands of kilometres away would
	// otherwise ask for billions of cells.
	minX, minY := int64(math.MaxInt32), int64(math.MaxInt32)
	maxX, maxY := int64(math.MinInt32), int64(math.MinInt32)
	for _, p := range c.Nodes {
		minX, maxX = min(minX, int64(p.X)), max(maxX, int64(p.X))
		minY, maxY = min(minY, int64(p.Y)), max(maxY, int64(p.Y))
	}
	if maxX-minX > maxSpan || maxY-minY > maxSpan {
		return nil, fmt.Errorf("road file spans %d km by %d km, more than %d km", (maxX-minX)/10_000, (maxY-minY)/10_000, maxSpan/10_000)
	}
	c.index()
	return c, nil
}

// maxSpan is the widest a road file's map may be, each way: 500 km, which keeps
// the grid under about a million cells (4 MB).
const maxSpan = 5_000_000 // decimetres

func (c *City) index() {
	n := len(c.Nodes)
	c.outStart = make([]int32, n+1)
	c.inStart = make([]int32, n+1)
	for _, s := range c.Segs {
		c.outStart[s.A+1]++
		c.inStart[s.B+1]++
		if !s.OneWay {
			c.outStart[s.B+1]++
			c.inStart[s.A+1]++
		}
	}
	for i := 0; i < n; i++ {
		c.outStart[i+1] += c.outStart[i]
		c.inStart[i+1] += c.inStart[i]
	}
	c.out = make([]Edge, c.outStart[n])
	c.in = make([]Edge, c.inStart[n])
	oi := append([]int32(nil), c.outStart[:n]...)
	ii := append([]int32(nil), c.inStart[:n]...)
	add := func(e Edge) {
		f, t := c.From(e), c.To(e)
		c.out[oi[f]] = e
		oi[f]++
		c.in[ii[t]] = e
		ii[t]++
	}
	for i := range c.Segs {
		add(Edge(2 * i))
		if !c.Segs[i].OneWay {
			add(Edge(2*i + 1))
		}
	}

	// Sides of the strait: junctions joined without crossing the border.
	parent := make([]int32, n)
	for i := range parent {
		parent[i] = int32(i)
	}
	find := func(x int32) int32 {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	var border []int
	for i, s := range c.Segs {
		if s.Border {
			border = append(border, i)
			continue
		}
		if ra, rb := find(s.A), find(s.B); ra != rb {
			parent[ra] = rb
		}
	}
	south := int32(0)
	for i, p := range c.Nodes {
		if p.Y < c.Nodes[south].Y {
			south = int32(i)
		}
	}
	singapore := find(south)
	c.Side = make([]uint8, n)
	for i := range c.Side {
		if find(int32(i)) == singapore {
			c.Side[i] = 1
		}
	}

	// Roads near a crossing queue up with it.
	const near = 8000 // decimetres
	for i := range c.Segs {
		s := &c.Segs[i]
		for _, b := range border {
			for _, p := range c.Segs[b].Shape {
				if dist(c.Nodes[s.A], p) < near || dist(c.Nodes[s.B], p) < near {
					s.NearBorder = true
				}
			}
		}
	}
	c.grid = newGrid(c.Nodes)
}

// dist is the straight-line distance in decimetres. It squares whole numbers
// and takes math.Sqrt, which every platform rounds the same way (unlike
// math.Hypot, which has assembly versions), so a run is identical on a
// server and in a browser.
func dist(a, b Point) float64 {
	dx, dy := int64(a.X)-int64(b.X), int64(a.Y)-int64(b.Y)
	return math.Sqrt(float64(dx*dx + dy*dy))
}

// Dist2 is the squared straight-line distance in square decimetres.
func Dist2(a, b Point) int64 {
	dx, dy := int64(a.X)-int64(b.X), int64(a.Y)-int64(b.Y)
	return dx*dx + dy*dy
}

// Dist returns the straight-line distance between two points in decimetres.
func Dist(a, b Point) float64 { return dist(a, b) }

// LatLon converts a point back to latitude and longitude.
func (c *City) LatLon(p Point) (lat, lon float64) {
	const mPerDegLat = 110574.0
	mPerDegLon := 111320.0 * math.Cos(c.Lat0*math.Pi/180)
	return c.Lat0 + float64(p.Y)/10/mPerDegLat, c.Lon0 + float64(p.X)/10/mPerDegLon
}

// At converts latitude and longitude to a point on the map.
func (c *City) At(lat, lon float64) Point {
	const mPerDegLat = 110574.0
	mPerDegLon := 111320.0 * math.Cos(c.Lat0*math.Pi/180)
	return Point{int32(math.Round((lon - c.Lon0) * mPerDegLon * 10)), int32(math.Round((lat - c.Lat0) * mPerDegLat * 10))}
}

// PointAt returns where a car is when it has driven pos decimetres along edge e.
func (c *City) PointAt(e Edge, pos int32) (x, y float32) {
	s := &c.Segs[e>>1]
	total := s.cum[len(s.cum)-1]
	if pos < 0 {
		pos = 0
	}
	if pos > s.Length {
		pos = s.Length
	}
	d := int32(int64(pos) * int64(total) / int64(s.Length))
	if e&1 == 1 {
		d = total - d
	}
	k := 1
	for k < len(s.cum)-1 && s.cum[k] < d {
		k++
	}
	a, b := s.Shape[k-1], s.Shape[k]
	span := s.cum[k] - s.cum[k-1]
	if span <= 0 {
		return float32(b.X) / 10, float32(b.Y) / 10
	}
	t := float32(d-s.cum[k-1]) / float32(span)
	return (float32(a.X) + t*float32(b.X-a.X)) / 10, (float32(a.Y) + t*float32(b.Y-a.Y)) / 10
}

// Traffic says how fast the roads are moving, in percent of their typical speed.
type Traffic struct {
	All    int32 // every road
	Border int32 // roads at the crossings, on top of All
}

// Normal traffic: every road at its typical speed.
var Normal = Traffic{All: 100, Border: 100}

// Times returns how many milliseconds each segment takes to drive.
func (c *City) Times(t Traffic) []int32 {
	times := make([]int32, len(c.Segs))
	for i := range c.Segs {
		s := &c.Segs[i]
		pct := int64(t.All)
		if s.NearBorder || s.Border {
			pct = pct * int64(t.Border) / 100
		}
		pct = max(pct, 1)
		times[i] = int32(max(int64(s.Length)*36000/(typicalKmh[s.Class]*pct), 1))
	}
	return times
}

// grid buckets junctions by 500 m squares for nearest-junction lookups.
type grid struct {
	minX, minY int32
	w, h       int32
	start      []int32
	nodes      []int32
}

const cell = 5000 // decimetres

func newGrid(nodes []Point) grid {
	g := grid{minX: math.MaxInt32, minY: math.MaxInt32}
	maxX, maxY := int32(math.MinInt32), int32(math.MinInt32)
	for _, p := range nodes {
		g.minX, g.minY = min(g.minX, p.X), min(g.minY, p.Y)
		maxX, maxY = max(maxX, p.X), max(maxY, p.Y)
	}
	g.w, g.h = (maxX-g.minX)/cell+1, (maxY-g.minY)/cell+1
	g.start = make([]int32, g.w*g.h+1)
	for _, p := range nodes {
		g.start[g.cellOf(p)+1]++
	}
	for i := 1; i < len(g.start); i++ {
		g.start[i] += g.start[i-1]
	}
	g.nodes = make([]int32, len(nodes))
	fill := append([]int32(nil), g.start[:len(g.start)-1]...)
	for i, p := range nodes {
		k := g.cellOf(p)
		g.nodes[fill[k]] = int32(i)
		fill[k]++
	}
	return g
}

func (g *grid) cellOf(p Point) int32 {
	cx := min(max((p.X-g.minX)/cell, 0), g.w-1)
	cy := min(max((p.Y-g.minY)/cell, 0), g.h-1)
	return cy*g.w + cx
}

// Nearest returns the junction closest to p that ok accepts, or -1.
func (c *City) Nearest(p Point, ok func(int32) bool) int32 {
	g := &c.grid
	cx := min(max((p.X-g.minX)/cell, 0), g.w-1)
	cy := min(max((p.Y-g.minY)/cell, 0), g.h-1)
	best, bestD := int32(-1), math.Inf(1)
	for ring := int32(0); ring < max(g.w, g.h); ring++ {
		// Every junction in a farther ring is at least (ring-1) cells away.
		if best >= 0 && float64(ring-1)*cell > bestD {
			break
		}
		for y := cy - ring; y <= cy+ring; y++ {
			for x := cx - ring; x <= cx+ring; x++ {
				if x < 0 || y < 0 || x >= g.w || y >= g.h || (max(abs(x-cx), abs(y-cy)) != ring) {
					continue
				}
				k := y*g.w + x
				for _, n := range g.nodes[g.start[k]:g.start[k+1]] {
					if d := dist(p, c.Nodes[n]); d < bestD || (d == bestD && n < best) {
						if ok == nil || ok(n) {
							best, bestD = n, d
						}
					}
				}
			}
		}
	}
	return best
}

func abs(x int32) int32 {
	if x < 0 {
		return -x
	}
	return x
}
