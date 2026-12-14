package sim

import (
	"math/rand/v2"
	"sort"

	"github.com/CheePheng/Flagdown/city"
)

// Busy places, where more rides start and end. The positions are rough and
// only shape where riders appear; nothing on the page names them.
var hotspots = []struct {
	lat, lon float64
	pull     int64
}{
	// Singapore
	{1.2840, 103.8515, 70}, // Raffles Place
	{1.3040, 103.8318, 70}, // Orchard Road
	{1.3003, 103.8559, 45}, // Bugis
	{1.2834, 103.8607, 40}, // Marina Bay
	{1.2833, 103.8443, 40}, // Chinatown
	{1.3331, 103.7420, 50}, // Jurong East
	{1.3530, 103.9450, 50}, // Tampines
	{1.4360, 103.7865, 45}, // Woodlands
	{1.3580, 103.9890, 55}, // Changi Airport
	{1.3180, 103.8930, 40}, // Paya Lebar
	{1.3508, 103.8484, 35}, // Bishan
	{1.4051, 103.9024, 35}, // Punggol
	{1.3504, 103.8727, 35}, // Serangoon
	{1.3039, 103.8743, 30}, // Kallang
	{1.3700, 103.8496, 35}, // Ang Mo Kio
	{1.4294, 103.8354, 30}, // Yishun
	{1.3150, 103.7650, 30}, // Clementi
	// Johor Bahru
	{1.4625, 103.7645, 70}, // city centre and JB Sentral
	{1.5020, 103.7775, 45}, // Southkey
	{1.5140, 103.6860, 40}, // Skudai, Paradigm
	{1.4810, 103.6560, 40}, // Bukit Indah
	{1.5200, 103.7960, 35}, // Taman Molek
	{1.5513, 103.7955, 35}, // Tebrau
	{1.4950, 103.7410, 30}, // Larkin
	{1.4705, 103.9030, 25}, // Pasir Gudang
	{1.4270, 103.6600, 25}, // Puteri Harbour
}

// demand picks places for rides to start and end on each side of the strait,
// weighted towards busy places.
type demand struct {
	side [2]places
}

type places struct {
	nodes []int32
	cum   []int64
	total int64
}

// pickupOK says whether a rider can stand at a junction: on a street, not an
// expressway, a slip road or a border bridge.
func pickupOK(c *city.City, n int32) bool {
	ok := func(e city.Edge) bool {
		s := c.Seg(e)
		return s.Class != city.Motorway && s.Class != city.Link && !s.Border
	}
	for _, e := range c.Out(n) {
		if ok(e) {
			return true
		}
	}
	for _, e := range c.In(n) {
		if ok(e) {
			return true
		}
	}
	return false
}

func newDemand(c *city.City) demand {
	const radius = int64(25_000) // decimetres: each busy place pulls within 2.5 km
	spots := make([]city.Point, len(hotspots))
	for i, h := range hotspots {
		spots[i] = c.At(h.lat, h.lon)
	}
	var d demand
	for n := range c.Nodes {
		if !pickupOK(c, int32(n)) {
			continue
		}
		w := int64(100)
		for i, h := range hotspots {
			if d2 := city.Dist2(c.Nodes[n], spots[i]); d2 < radius*radius {
				w += h.pull * 10 * (radius*radius - d2) / (radius * radius)
			}
		}
		p := &d.side[c.Side[n]]
		p.total += w
		p.nodes = append(p.nodes, int32(n))
		p.cum = append(p.cum, p.total)
	}
	return d
}

// pick draws a place on one side of the strait.
func (d *demand) pick(rng *rand.Rand, side uint8) int32 {
	p := &d.side[side]
	r := rng.Int64N(p.total)
	return p.nodes[sort.Search(len(p.cum), func(i int) bool { return p.cum[i] > r })]
}
