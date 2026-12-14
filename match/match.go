// Package match decides which car picks up which rider when several riders
// are waiting at once.
package match

import "math"

// Forbidden marks a rider and car that must not be paired (the car is too far).
const Forbidden = int64(1) << 50

// Solver finds the cheapest way to pair riders with cars. It keeps its scratch
// memory between calls, so a Solver must not be shared between goroutines.
type Solver struct {
	a                []int64
	u, v, minv       []int64
	p, way           []int
	used             []bool
	rowsCap, colsCap int
	tcost, tleave    []int64
	tpick            []int
}

// Assign pairs n riders with m cars. cost[i*m+j] is the cost of sending car j
// to rider i, or Forbidden; leave[i] is the cost of leaving rider i waiting
// until the next round. It writes the chosen car for each rider into car
// (-1 for none) and returns the total cost. No two riders get the same car,
// and no other choice costs less in total.
//
// This is the Hungarian method in its shortest-augmenting-path form, O(n²(m+n)):
// each rider also gets a private "wait" column priced at leave[i].
func (s *Solver) Assign(n, m int, cost, leave []int64, car []int) int64 {
	if n == 0 {
		return 0
	}
	cols := m + n
	s.grow(n, cols)
	// a is 1-indexed: row i, column j at a[i*(cols+1)+j].
	w := cols + 1
	for i := 1; i <= n; i++ {
		row := s.a[i*w : (i+1)*w]
		for j := 1; j <= m; j++ {
			row[j] = min(cost[(i-1)*m+j-1], Forbidden)
		}
		for j := m + 1; j <= cols; j++ {
			row[j] = Forbidden
		}
		row[m+i] = leave[i-1]
	}
	u, v, p, way, minv, used := s.u[:n+1], s.v[:cols+1], s.p[:cols+1], s.way[:cols+1], s.minv[:cols+1], s.used[:cols+1]
	clear(u)
	clear(v)
	clear(p)
	for i := 1; i <= n; i++ {
		p[0] = i
		j0 := 0
		for j := range minv {
			minv[j] = math.MaxInt64
			used[j] = false
		}
		for {
			used[j0] = true
			i0, delta, j1 := p[j0], int64(math.MaxInt64), 0
			row := s.a[i0*w : (i0+1)*w]
			for j := 1; j <= cols; j++ {
				if used[j] {
					continue
				}
				if cur := row[j] - u[i0] - v[j]; cur < minv[j] {
					minv[j], way[j] = cur, j0
				}
				if minv[j] < delta {
					delta, j1 = minv[j], j
				}
			}
			for j := 0; j <= cols; j++ {
				if used[j] {
					u[p[j]] += delta
					v[j] -= delta
				} else {
					minv[j] -= delta
				}
			}
			j0 = j1
			if p[j0] == 0 {
				break
			}
		}
		for j0 != 0 {
			j1 := way[j0]
			p[j0] = p[j1]
			j0 = j1
		}
	}
	var total int64
	for i := range car[:n] {
		car[i] = -1
	}
	for j := 1; j <= cols; j++ {
		if i := p[j]; i != 0 {
			total += s.a[i*w+j]
			if j <= m {
				car[i-1] = j - 1
			}
		}
	}
	return total
}

// Pair is Assign for any shape of problem. The method's cost grows with the
// square of the number of rows, so when riders outnumber cars (a rush hour)
// it solves the same problem turned around: each car picks a rider or none,
// with costs reduced by what leaving that rider would have cost.
func (s *Solver) Pair(n, m int, cost, leave []int64, car []int) int64 {
	if n <= m {
		return s.Assign(n, m, cost, leave, car)
	}
	if cap(s.tcost) < n*m {
		s.tcost = make([]int64, n*m)
	}
	if cap(s.tleave) < m {
		s.tleave = make([]int64, m)
		s.tpick = make([]int, m)
	}
	tcost, tleave, tpick := s.tcost[:n*m], s.tleave[:m], s.tpick[:m]
	var base int64
	for i := 0; i < n; i++ {
		base += leave[i]
		for j := 0; j < m; j++ {
			if c := cost[i*m+j]; c >= Forbidden {
				tcost[j*n+i] = Forbidden
			} else {
				tcost[j*n+i] = c - leave[i]
			}
		}
	}
	clear(tleave)
	total := s.Assign(m, n, tcost, tleave, tpick) + base
	for i := range car[:n] {
		car[i] = -1
	}
	for j, i := range tpick {
		if i >= 0 {
			car[i] = j
		}
	}
	return total
}

func (s *Solver) grow(n, cols int) {
	if n <= s.rowsCap && cols <= s.colsCap && len(s.a) >= (n+1)*(cols+1) {
		return
	}
	s.rowsCap, s.colsCap = max(n, s.rowsCap), max(cols, s.colsCap)
	s.a = make([]int64, (s.rowsCap+1)*(s.colsCap+1))
	s.u = make([]int64, s.rowsCap+1)
	s.v = make([]int64, s.colsCap+1)
	s.minv = make([]int64, s.colsCap+1)
	s.p = make([]int, s.colsCap+1)
	s.way = make([]int, s.colsCap+1)
	s.used = make([]bool, s.colsCap+1)
}
