package match

import (
	"math/rand/v2"
	"testing"
)

// brute tries every way of giving riders distinct cars (or none).
func brute(n, m int, cost, leave []int64) int64 {
	best := int64(-1)
	taken := make([]bool, m)
	var rec func(i int, sum int64)
	rec = func(i int, sum int64) {
		if i == n {
			if best < 0 || sum < best {
				best = sum
			}
			return
		}
		rec(i+1, sum+leave[i])
		for j := 0; j < m; j++ {
			if !taken[j] && cost[i*m+j] < Forbidden {
				taken[j] = true
				rec(i+1, sum+cost[i*m+j])
				taken[j] = false
			}
		}
	}
	rec(0, 0)
	return best
}

func check(t *testing.T, s *Solver, n, m int, cost, leave []int64) {
	t.Helper()
	car := make([]int, n)
	got := s.Pair(n, m, cost, leave, car)
	if want := brute(n, m, cost, leave); got != want {
		t.Fatalf("n=%d m=%d: total %d, best possible %d\ncost %v\nleave %v", n, m, got, want, cost, leave)
	}
	var sum int64
	seen := map[int]bool{}
	for i, j := range car {
		if j < 0 {
			sum += leave[i]
			continue
		}
		if seen[j] {
			t.Fatalf("car %d given to two riders", j)
		}
		if cost[i*m+j] >= Forbidden {
			t.Fatalf("rider %d got car %d, which is out of reach", i, j)
		}
		seen[j] = true
		sum += cost[i*m+j]
	}
	if sum != got {
		t.Fatalf("returned total %d, the pairs add up to %d", got, sum)
	}
}

func TestAgainstBruteForce(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 8))
	var s Solver
	for k := 0; k < 6000; k++ {
		n, m := rng.IntN(7), rng.IntN(7)
		cost := make([]int64, n*m)
		for i := range cost {
			if rng.IntN(4) == 0 {
				cost[i] = Forbidden
			} else {
				cost[i] = int64(rng.IntN(600))
			}
		}
		leave := make([]int64, n)
		for i := range leave {
			leave[i] = int64(300 + rng.IntN(600))
		}
		check(t, &s, n, m, cost, leave)
	}
}

func TestNearestIsNotAlwaysBest(t *testing.T) {
	// Car 0 is nearest for both riders. Giving it to rider 0 (first come,
	// first served) sends car 1 eight minutes to rider 1: 1+8 = 9 minutes of
	// empty driving. Swapping them costs 2+3 = 5.
	cost := []int64{
		1, 2,
		3, 8,
	}
	car := make([]int, 2)
	var s Solver
	if total := s.Assign(2, 2, cost, []int64{100, 100}, car); total != 5 || car[0] != 1 || car[1] != 0 {
		t.Fatalf("got cars %v for %d minutes, want [1 0] for 5", car, total)
	}
}

func FuzzAssign(f *testing.F) {
	f.Add([]byte{3, 4, 10, 20, 30, 40, 50, 60, 70, 80, 90, 1, 2, 3, 200})
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < 2 {
			return
		}
		n, m := int(b[0]%6), int(b[1]%7)
		b = b[2:]
		at := func(i int) int64 {
			if len(b) == 0 {
				return 1
			}
			v := b[i%len(b)]
			if v == 255 {
				return Forbidden
			}
			return int64(v)
		}
		cost := make([]int64, n*m)
		for i := range cost {
			cost[i] = at(i)
		}
		leave := make([]int64, n)
		for i := range leave {
			leave[i] = 100 + at(n*m+i)%200
		}
		var s Solver
		check(t, &s, n, m, cost, leave)
	})
}

func BenchmarkAssign60x120(b *testing.B) {
	rng := rand.New(rand.NewPCG(9, 10))
	n, m := 60, 120
	cost := make([]int64, n*m)
	for i := range cost {
		cost[i] = int64(rng.IntN(600000))
	}
	leave := make([]int64, n)
	for i := range leave {
		leave[i] = 600001
	}
	car := make([]int, n)
	var s Solver
	for b.Loop() {
		s.Assign(n, m, cost, leave, car)
	}
}
