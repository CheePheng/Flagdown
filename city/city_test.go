package city

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"testing"
)

var testCity = Default()

func TestMap(t *testing.T) {
	c := testCity
	if len(c.Nodes) < 40000 || len(c.Segs) < 50000 {
		t.Fatalf("map too small: %d junctions, %d road pieces", len(c.Nodes), len(c.Segs))
	}
	border := 0
	for _, s := range c.Segs {
		if s.Border {
			border++
			if !s.NearBorder {
				t.Error("a crossing must count as near the border")
			}
		}
	}
	if border != 4 {
		t.Errorf("%d border pieces, want 4: one each way on the Causeway and on the Second Link", border)
	}
	var sides [2]int
	for _, s := range c.Side {
		sides[s]++
	}
	if sides[0] < 5000 || sides[1] < 20000 {
		t.Errorf("sides %v: want Johor Bahru and Singapore both well covered", sides)
	}
	jb, sg := c.Nearest(c.At(1.4625, 103.7645), nil), c.Nearest(c.At(1.2840, 103.8515), nil)
	if c.Side[jb] != 0 || c.Side[sg] != 1 {
		t.Errorf("JB Sentral is on side %d and Raffles Place on side %d, want 0 and 1", c.Side[jb], c.Side[sg])
	}
	lat, lon := c.LatLon(c.Nodes[sg])
	if lat < 1.27 || lat > 1.30 || lon < 103.84 || lon > 103.86 {
		t.Errorf("Raffles Place maps back to %.4f, %.4f", lat, lon)
	}
}

func TestSearchesAgree(t *testing.T) {
	c := testCity
	r := NewRouter(c)
	for _, traffic := range []Traffic{Normal, {All: 75, Border: 12}} {
		times := c.Times(traffic)
		dist := make([]int32, len(c.Nodes))
		rng := rand.New(rand.NewPCG(1, 2))
		for i := 0; i < 30; i++ {
			to := int32(rng.IntN(len(c.Nodes)))
			r.TimesTo(to, times, 12*60*1000, dist)
			var reached []int32
			for n, d := range dist {
				if d != Inf {
					reached = append(reached, int32(n))
				}
			}
			for j := 0; j < 8; j++ {
				from := reached[rng.IntN(len(reached))]
				path, ms := r.Route(from, to, times)
				if ms != dist[from] {
					t.Fatalf("%d to %d: A* takes %d ms, the reverse search says %d", from, to, ms, dist[from])
				}
				if PathTime(path, times) != ms {
					t.Fatalf("A* path adds up to %d ms, reported %d", PathTime(path, times), ms)
				}
				p, ok := c.PathTo(from, dist, times)
				if !ok || PathTime(p, times) != dist[from] {
					t.Fatalf("followed path takes %d ms, want %d", PathTime(p, times), dist[from])
				}
				for k, e := range p {
					if k == 0 && c.From(e) != from || k > 0 && c.From(e) != c.To(p[k-1]) {
						t.Fatal("followed path is not continuous")
					}
				}
				if len(p) > 0 && c.To(p[len(p)-1]) != to {
					t.Fatal("followed path does not end at the target")
				}
			}
		}
	}
}

func TestEveryPlaceReachable(t *testing.T) {
	c := testCity
	r := NewRouter(c)
	times := c.Times(Normal)
	rng := rand.New(rand.NewPCG(3, 4))
	for i := 0; i < 50; i++ {
		from, to := int32(rng.IntN(len(c.Nodes))), int32(rng.IntN(len(c.Nodes)))
		if _, ms := r.Route(from, to, times); ms == Inf {
			t.Fatalf("no way from %d to %d", from, to)
		}
	}
}

func TestNearest(t *testing.T) {
	c := testCity
	rng := rand.New(rand.NewPCG(5, 6))
	for i := 0; i < 200; i++ {
		p := Point{int32(rng.IntN(500000) - 250000), int32(rng.IntN(400000) - 200000)}
		odd := func(n int32) bool { return n%2 == 1 }
		got := c.Nearest(p, odd)
		best := int32(-1)
		for n := range c.Nodes {
			if odd(int32(n)) && (best < 0 || dist(p, c.Nodes[n]) < dist(p, c.Nodes[best])) {
				best = int32(n)
			}
		}
		if dist(p, c.Nodes[got]) != dist(p, c.Nodes[best]) {
			t.Fatalf("nearest to %v: got %d at %.0f dm, want %d at %.0f dm", p, got, dist(p, c.Nodes[got]), best, dist(p, c.Nodes[best]))
		}
	}
}

func TestPointAt(t *testing.T) {
	c := testCity
	for i := 0; i < 2000; i += 37 {
		s := &c.Segs[i]
		x, y := c.PointAt(Edge(2*i), 0)
		if x != float32(s.Shape[0].X)/10 || y != float32(s.Shape[0].Y)/10 {
			t.Fatalf("segment %d starts at %v,%v, want its first junction", i, x, y)
		}
		x, y = c.PointAt(Edge(2*i+1), 0)
		last := s.Shape[len(s.Shape)-1]
		if x != float32(last.X)/10 || y != float32(last.Y)/10 {
			t.Fatalf("segment %d driven backwards starts at %v,%v, want its last junction", i, x, y)
		}
	}
}

// roadFile writes a road file holding the given junctions and one two-way road
// from the first to the second.
func roadFile(nodes ...Point) []byte {
	b := binary.AppendUvarint([]byte("FLGD"), 1)
	b = binary.LittleEndian.AppendUint64(b, math.Float64bits(1.4))
	b = binary.LittleEndian.AppendUint64(b, math.Float64bits(103.8))
	b = binary.AppendUvarint(b, uint64(len(nodes)))
	var x, y int64
	for _, p := range nodes {
		b = binary.AppendVarint(b, int64(p.X)-x)
		b = binary.AppendVarint(b, int64(p.Y)-y)
		x, y = int64(p.X), int64(p.Y)
	}
	b = binary.AppendUvarint(b, 1) // road pieces
	b = binary.AppendUvarint(b, 0) // from
	b = binary.AppendUvarint(b, 1) // to
	b = append(b, 0, 0)            // class, flags
	b = binary.AppendUvarint(b, 100)
	return binary.AppendUvarint(b, 0) // shape points between
}

func TestDecodeVastMap(t *testing.T) {
	c, err := Decode(roadFile(Point{0, 0}, Point{4_000_000, -4_000_000}))
	if err != nil {
		t.Fatalf("a map 400 km across: %v", err)
	}
	if got := c.Nearest(Point{3_900_000, -3_900_000}, nil); got != 1 {
		t.Errorf("nearest junction %d, want 1", got)
	}
	// A damaged file can put a junction anywhere. Before the limit, the grid's
	// size overflowed for the last two: the decoder panicked on the first and
	// set aside hundreds of megabytes for the second.
	for _, far := range []Point{{6_000_000, 0}, {0, -6_000_000}, {231_700_000, 231_700_000}, {math.MaxInt32, math.MinInt32}} {
		if _, err := Decode(roadFile(Point{0, 0}, far)); err == nil {
			t.Errorf("decoded a map reaching %v", far)
		}
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(jbsg[:300])
	f.Add([]byte("FLGD\x01"))
	f.Add(roadFile(Point{0, 0}, Point{4_000_000, -4_000_000}))
	f.Fuzz(func(t *testing.T, data []byte) {
		c, err := Decode(data)
		if err == nil && (len(c.Nodes) == 0 || len(c.Segs) == 0) {
			t.Fatal("decoded an empty map without an error")
		}
	})
}

func BenchmarkTimesTo(b *testing.B) {
	c := testCity
	r := NewRouter(c)
	times := c.Times(Normal)
	dist := make([]int32, len(c.Nodes))
	orchard := c.Nearest(c.At(1.3040, 103.8318), nil)
	reached := 0
	for b.Loop() {
		reached = r.TimesTo(orchard, times, 10*60*1000, dist)
	}
	b.ReportMetric(float64(reached), "junctions")
}

func BenchmarkRoute(b *testing.B) {
	c := testCity
	r := NewRouter(c)
	times := c.Times(Normal)
	from, to := c.Nearest(c.At(1.3040, 103.8318), nil), c.Nearest(c.At(1.3530, 103.9450), nil)
	for b.Loop() {
		r.Route(from, to, times)
	}
}
