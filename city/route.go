package city

// Router runs shortest-path searches on a city. It keeps its scratch memory
// between searches, so a Router must not be shared between goroutines.
type Router struct {
	c     *City
	g     []int32
	prev  []Edge
	stamp []uint32
	cur   uint32
	h     queue
}

// NewRouter returns a router for c.
func NewRouter(c *City) *Router {
	n := len(c.Nodes)
	return &Router{c: c, g: make([]int32, n), prev: make([]Edge, n), stamp: make([]uint32, n)}
}

// TimesTo fills dist (one entry per junction) with the driving time in
// milliseconds from each junction to target, for junctions at most limit away;
// the rest get Inf. It returns how many junctions it reached. This is the
// search a dispatcher runs once per rider: afterwards the time from any car
// to that rider is a lookup.
func (r *Router) TimesTo(target int32, times []int32, limit int32, dist []int32) (reached int) {
	for i := range dist {
		dist[i] = Inf
	}
	dist[target] = 0
	q := r.h[:0]
	q.push(item{0, 0, target})
	for len(q) > 0 {
		it := q.pop()
		u, d := it.node, it.g
		if d > dist[u] {
			continue
		}
		reached++
		for _, e := range r.c.In(u) {
			v := r.c.From(e)
			if nd := d + times[e>>1]; nd <= limit && nd < dist[v] {
				dist[v] = nd
				q.push(item{int64(nd), nd, v})
			}
		}
	}
	r.h = q
	return reached
}

// PathTo follows a TimesTo result from junction from to its target and returns
// the edges to drive (none if from is the target). ok is false if from is out
// of reach or the result no longer fits times (the traffic changed since).
func (c *City) PathTo(from int32, dist []int32, times []int32) (path []Edge, ok bool) {
	if dist[from] == Inf {
		return nil, false
	}
	for u := from; dist[u] != 0; {
		next := Edge(-1)
		for _, e := range c.Out(u) {
			if v := c.To(e); dist[v] != Inf && dist[v]+times[e>>1] == dist[u] {
				next = e
				break
			}
		}
		if next < 0 {
			return nil, false
		}
		path = append(path, next)
		u = c.To(next)
	}
	return path, true
}

// Route returns the quickest way from one junction to another (A* search)
// and how many milliseconds it takes.
func (r *Router) Route(from, to int32, times []int32) ([]Edge, int32) {
	if from == to {
		return nil, 0
	}
	c := r.c
	r.cur++
	if r.cur == 0 {
		clear(r.stamp)
		r.cur = 1
	}
	goal := c.Nodes[to]
	// A lower bound on the time left: the straight line at the top speed,
	// shaved by 2% so rounding in the segment times never makes it too high.
	bound := func(n int32) int64 { return int64(dist(c.Nodes[n], goal) * 4.7) }
	r.stamp[from], r.g[from], r.prev[from] = r.cur, 0, -1
	q := r.h[:0]
	q.push(item{bound(from), 0, from})
	for len(q) > 0 {
		it := q.pop()
		u := it.node
		if it.g > r.g[u] {
			continue
		}
		if u == to {
			break
		}
		for _, e := range c.Out(u) {
			v := c.To(e)
			ng := it.g + times[e>>1]
			if r.stamp[v] != r.cur || ng < r.g[v] {
				r.stamp[v], r.g[v], r.prev[v] = r.cur, ng, e
				q.push(item{int64(ng) + bound(v), ng, v})
			}
		}
	}
	r.h = q
	if r.stamp[to] != r.cur {
		return nil, Inf
	}
	var path []Edge
	for n := to; n != from; n = c.From(r.prev[n]) {
		path = append(path, r.prev[n])
	}
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}
	return path, r.g[to]
}

// PathTime adds up how long a path takes.
func PathTime(path []Edge, times []int32) int32 {
	var t int32
	for _, e := range path {
		t += times[e>>1]
	}
	return t
}

// PathLength adds up how long a path is, in decimetres.
func (c *City) PathLength(path []Edge) int64 {
	var l int64
	for _, e := range path {
		l += int64(c.Segs[e>>1].Length)
	}
	return l
}

type item struct {
	key  int64
	g    int32
	node int32
}

// queue is a binary min-heap ordered by key, then junction, so every search
// visits junctions in the same order on every machine.
type queue []item

func (q item) less(o item) bool { return q.key < o.key || (q.key == o.key && q.node < o.node) }

func (q *queue) push(it item) {
	*q = append(*q, it)
	h := *q
	i := len(h) - 1
	for i > 0 {
		p := (i - 1) / 2
		if !h[i].less(h[p]) {
			break
		}
		h[i], h[p] = h[p], h[i]
		i = p
	}
}

func (q *queue) pop() item {
	h := *q
	top := h[0]
	last := len(h) - 1
	h[0] = h[last]
	h = h[:last]
	i := 0
	for {
		l, small := 2*i+1, i
		if l < len(h) && h[l].less(h[small]) {
			small = l
		}
		if r := l + 1; r < len(h) && h[r].less(h[small]) {
			small = r
		}
		if small == i {
			break
		}
		h[i], h[small] = h[small], h[i]
		i = small
	}
	*q = h
	return top
}
