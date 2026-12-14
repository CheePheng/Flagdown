package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
)

// Road classes, numbered as city.Class numbers them.
var classOf = map[string]uint8{
	"motorway": 0, "trunk": 1, "primary": 2, "secondary": 3, "tertiary": 4,
	"motorway_link": 5, "trunk_link": 5, "primary_link": 5, "secondary_link": 5, "tertiary_link": 5,
}

// Lines drawn across the water at the two road crossings of the Strait of
// Johor (lat, lon pairs): the Causeway and the Second Link. A road piece that
// crosses one of them is a border crossing. The builder checks that cutting
// them splits the map into exactly two sides, so a change in the map data
// fails the build instead of silently losing the border.
var cutLines = [][2][2]float64{
	{{1.4525, 103.7630}, {1.4525, 103.7750}}, // Causeway, mid-strait
	{{1.3503, 103.6214}, {1.3623, 103.6300}}, // Second Link, along the water under the bridge
}

func crossesBorder(p []pt) bool {
	side := func(a, b, c pt) float64 { return (b.x-a.x)*(c.y-a.y) - (b.y-a.y)*(c.x-a.x) }
	for _, l := range cutLines {
		q1, q2 := project(l[0][0], l[0][1]), project(l[1][0], l[1][1])
		for i := 1; i < len(p); i++ {
			if (side(q1, q2, p[i-1]) > 0) != (side(q1, q2, p[i]) > 0) &&
				(side(p[i-1], p[i], q1) > 0) != (side(p[i-1], p[i], q2) > 0) {
				return true
			}
		}
	}
	return false
}

// Projection centre: the middle of the area.
const lat0, lon0 = 1.41, 103.82

type pt struct{ x, y float64 }

func project(lat, lon float64) pt {
	const mPerDegLat = 110574.0
	mPerDegLon := 111320.0 * math.Cos(lat0*math.Pi/180)
	return pt{(lon - lon0) * mPerDegLon, (lat - lat0) * mPerDegLat}
}

func haversine(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371008.8
	p1, p2 := lat1*math.Pi/180, lat2*math.Pi/180
	dp, dl := p2-p1, (lon2-lon1)*math.Pi/180
	h := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	return 2 * r * math.Asin(math.Sqrt(h))
}

func onewayOf(t map[string]string) int8 {
	switch t["oneway"] {
	case "yes", "true", "1":
		return 1
	case "-1", "reverse":
		return -1
	case "no", "false", "0":
		return 0
	}
	if t["junction"] == "roundabout" || t["junction"] == "circular" {
		return 1
	}
	if t["highway"] == "motorway" || t["highway"] == "motorway_link" {
		return 1
	}
	return 0
}

type seg struct {
	a, b   int64
	pts    []pt
	class  uint8
	oneway bool
	border bool
}

func build(ways []osmWay, out string) error {
	uses := map[int64]int{}
	coord := map[int64]pt{}
	for _, w := range ways {
		if _, ok := classOf[w.Tags["highway"]]; !ok {
			continue
		}
		for i, id := range w.Nodes {
			uses[id]++
			if i == 0 || i == len(w.Nodes)-1 {
				uses[id]++
			}
			coord[id] = project(w.Geometry[i].Lat, w.Geometry[i].Lon)
		}
	}

	var segs []seg
	borderWays := 0
	for _, w := range ways {
		cls, ok := classOf[w.Tags["highway"]]
		if !ok {
			continue
		}
		ow := onewayOf(w.Tags)
		start := 0
		for i := 1; i < len(w.Nodes); i++ {
			if uses[w.Nodes[i]] < 2 && i < len(w.Nodes)-1 {
				continue
			}
			p := make([]pt, 0, i-start+1)
			for j := start; j <= i; j++ {
				p = append(p, coord[w.Nodes[j]])
			}
			border := crossesBorder(p)
			if border {
				borderWays++
			}
			s := seg{a: w.Nodes[start], b: w.Nodes[i], pts: p, class: cls, oneway: ow != 0, border: border}
			if ow == -1 {
				s.a, s.b = s.b, s.a
				for l, r := 0, len(s.pts)-1; l < r; l, r = l+1, r-1 {
					s.pts[l], s.pts[r] = s.pts[r], s.pts[l]
				}
			}
			if s.a != s.b {
				segs = append(segs, s)
			}
			start = i
		}
	}

	// Graph nodes, numbered in first-seen order for now.
	idx := map[int64]int32{}
	var ids []int64
	for _, s := range segs {
		for _, id := range [2]int64{s.a, s.b} {
			if _, ok := idx[id]; !ok {
				idx[id] = int32(len(ids))
				ids = append(ids, id)
			}
		}
	}
	n := len(ids)
	adj := make([][]int32, n)
	for _, s := range segs {
		a, b := idx[s.a], idx[s.b]
		adj[a] = append(adj[a], b)
		if !s.oneway {
			adj[b] = append(adj[b], a)
		}
	}

	// Keep the largest strongly connected part, so every kept place can reach
	// every other one and no car is ever stranded by a one-way mistake or the
	// edge of the map.
	comp := scc(adj)
	size := map[int32]int{}
	for _, c := range comp {
		size[c]++
	}
	best, bestN := int32(-1), 0
	for c, k := range size {
		if k > bestN || (k == bestN && c < best) {
			best, bestN = c, k
		}
	}
	var kept []int32
	for i := 0; i < n; i++ {
		if comp[i] == best {
			kept = append(kept, int32(i))
		}
	}
	sort.SliceStable(kept, func(i, j int) bool {
		mi, mj := morton(coord[ids[kept[i]]]), morton(coord[ids[kept[j]]])
		if mi != mj {
			return mi < mj
		}
		return ids[kept[i]] < ids[kept[j]]
	})
	newIdx := make([]int32, n)
	for i := range newIdx {
		newIdx[i] = -1
	}
	for k, i := range kept {
		newIdx[i] = int32(k)
	}

	type outSeg struct {
		a, b   int32
		class  uint8
		flags  uint8
		length uint32 // decimetres
		inner  []pt
	}
	var outs []outSeg
	for _, s := range segs {
		a, b := newIdx[idx[s.a]], newIdx[idx[s.b]]
		if a < 0 || b < 0 {
			continue
		}
		length := 0.0
		for i := 1; i < len(s.pts); i++ {
			length += math.Hypot(s.pts[i].x-s.pts[i-1].x, s.pts[i].y-s.pts[i-1].y)
		}
		simple := simplify(s.pts, 2.5)
		var flags uint8
		if s.oneway {
			flags |= 1
		}
		if s.border {
			flags |= 2
		}
		dm := uint32(math.Round(length * 10))
		if dm == 0 {
			dm = 1
		}
		outs = append(outs, outSeg{a, b, s.class, flags, dm, simple[1 : len(simple)-1]})
	}
	sort.SliceStable(outs, func(i, j int) bool {
		if outs[i].a != outs[j].a {
			return outs[i].a < outs[j].a
		}
		return outs[i].b < outs[j].b
	})

	// Check the border: without the crossings, the map must fall into two big sides.
	parent := make([]int32, len(kept))
	for i := range parent {
		parent[i] = int32(i)
	}
	var find func(int32) int32
	find = func(x int32) int32 {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	crossings := 0
	for _, s := range outs {
		if s.flags&2 != 0 {
			crossings++
			a := coord[ids[kept[s.a]]]
			log.Printf("  border piece %d->%d from (%.0f, %.0f) m, %d m, class %d, oneway %v", s.a, s.b, a.x, a.y, s.length/10, s.class, s.flags&1 != 0)
			continue
		}
		ra, rb := find(s.a), find(s.b)
		if ra != rb {
			parent[ra] = rb
		}
	}
	sides := map[int32]int{}
	for i := range kept {
		sides[find(int32(i))]++
	}
	var big []int
	for _, k := range sides {
		if k > len(kept)/20 {
			big = append(big, k)
		}
	}
	sort.Ints(big)
	log.Printf("graph: %d of %d nodes kept, %d segments, %d border segments (%d before pruning), sides %v",
		len(kept), n, len(outs), crossings, borderWays, big)
	if len(big) != 2 || len(sides) != 2 {
		return fmt.Errorf("the border crossings should split the map into exactly two sides, got %d parts (%d big)", len(sides), len(big))
	}

	var buf bytes.Buffer
	buf.WriteString("FLGD")
	putU(&buf, 1)
	_ = binary.Write(&buf, binary.LittleEndian, [2]float64{lat0, lon0})
	putU(&buf, uint64(len(kept)))
	var px, py int64
	for _, i := range kept {
		x, y := quant(coord[ids[i]])
		putS(&buf, x-px)
		putS(&buf, y-py)
		px, py = x, y
	}
	putU(&buf, uint64(len(outs)))
	for _, s := range outs {
		putU(&buf, uint64(s.a))
		putU(&buf, uint64(s.b))
		buf.WriteByte(s.class)
		buf.WriteByte(s.flags)
		putU(&buf, uint64(s.length))
		putU(&buf, uint64(len(s.inner)))
		px, py = quant(coord[ids[kept[s.a]]])
		for _, p := range s.inner {
			x, y := quant(p)
			putS(&buf, x-px)
			putS(&buf, y-py)
			px, py = x, y
		}
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	log.Printf("wrote %s, %.0f KB", out, float64(buf.Len())/1024)
	return os.WriteFile(out, buf.Bytes(), 0o644)
}

func quant(p pt) (int64, int64) { return int64(math.Round(p.x * 10)), int64(math.Round(p.y * 10)) }

func putU(b *bytes.Buffer, v uint64) { b.Write(binary.AppendUvarint(nil, v)) }
func putS(b *bytes.Buffer, v int64)  { b.Write(binary.AppendVarint(nil, v)) }

// morton interleaves 10 m grid coordinates so nearby places get nearby numbers.
func morton(p pt) uint64 {
	x := uint64(math.Max(0, (p.x+40000)/10))
	y := uint64(math.Max(0, (p.y+40000)/10))
	var m uint64
	for i := 0; i < 16; i++ {
		m |= (x>>i&1)<<(2*i) | (y>>i&1)<<(2*i+1)
	}
	return m
}

// simplify is Douglas–Peucker: it drops points closer than tol metres to the line kept.
func simplify(p []pt, tol float64) []pt {
	if len(p) <= 2 {
		return p
	}
	keep := make([]bool, len(p))
	keep[0], keep[len(p)-1] = true, true
	var rec func(i, j int)
	rec = func(i, j int) {
		if j-i < 2 {
			return
		}
		ax, ay, bx, by := p[i].x, p[i].y, p[j].x, p[j].y
		dx, dy := bx-ax, by-ay
		l2 := dx*dx + dy*dy
		worst, at := 0.0, -1
		for k := i + 1; k < j; k++ {
			var d float64
			if l2 == 0 {
				d = math.Hypot(p[k].x-ax, p[k].y-ay)
			} else {
				t := math.Max(0, math.Min(1, ((p[k].x-ax)*dx+(p[k].y-ay)*dy)/l2))
				d = math.Hypot(p[k].x-(ax+t*dx), p[k].y-(ay+t*dy))
			}
			if d > worst {
				worst, at = d, k
			}
		}
		if worst > tol {
			keep[at] = true
			rec(i, at)
			rec(at, j)
		}
	}
	rec(0, len(p)-1)
	out := make([]pt, 0, len(p))
	for k, ok := range keep {
		if ok {
			out = append(out, p[k])
		}
	}
	return out
}

// scc labels the strongly connected components of a directed graph (Tarjan, without recursion).
func scc(adj [][]int32) []int32 {
	n := len(adj)
	index, low, comp := make([]int32, n), make([]int32, n), make([]int32, n)
	on := make([]bool, n)
	for i := range index {
		index[i], comp[i] = -1, -1
	}
	type frame struct {
		v  int32
		ei int
	}
	var stack []int32
	var next, ncomp int32
	for s := int32(0); s < int32(n); s++ {
		if index[s] != -1 {
			continue
		}
		index[s], low[s] = next, next
		next++
		stack = append(stack, s)
		on[s] = true
		call := []frame{{s, 0}}
		for len(call) > 0 {
			f := &call[len(call)-1]
			v := f.v
			if f.ei < len(adj[v]) {
				w := adj[v][f.ei]
				f.ei++
				if index[w] == -1 {
					index[w], low[w] = next, next
					next++
					stack = append(stack, w)
					on[w] = true
					call = append(call, frame{w, 0})
				} else if on[w] && index[w] < low[v] {
					low[v] = index[w]
				}
				continue
			}
			if low[v] == index[v] {
				for {
					w := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					on[w] = false
					comp[w] = ncomp
					if w == v {
						break
					}
				}
				ncomp++
			}
			call = call[:len(call)-1]
			if len(call) > 0 {
				if u := call[len(call)-1].v; low[v] < low[u] {
					low[u] = low[v]
				}
			}
		}
	}
	return comp
}
