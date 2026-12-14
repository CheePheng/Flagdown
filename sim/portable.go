package sim

import (
	"math"
	"math/rand/v2"
)

// ln is the natural logarithm, written out (fdlibm's algorithm, as in Go's
// own portable math.Log) because math.Log and rand's ExpFloat64 take
// assembly shortcuts on some CPUs. Doing the same floating-point steps
// everywhere is what lets a browser and a CI server play an identical city.
// Each product that feeds a sum is wrapped in float64(), which stops the
// compiler fusing the two into one multiply-add on CPUs that have one (arm64,
// for one), since that rounds differently.
func ln(x float64) float64 {
	const (
		ln2Hi = 6.93147180369123816490e-01
		ln2Lo = 1.90821492927058770002e-10
		l1    = 6.666666666666735130e-01
		l2    = 3.999999999940941908e-01
		l3    = 2.857142874366239149e-01
		l4    = 2.222219843214978396e-01
		l5    = 1.818357216161805012e-01
		l6    = 1.531383769920937332e-01
		l7    = 1.479819860511658591e-01
	)
	if !(x > 0) || x < 0x1p-1022 {
		return math.Inf(-1)
	}
	// x = f1 × 2^k with f1 in [0.5, 1), taken from the bits.
	bits := math.Float64bits(x)
	k := int((bits>>52)&0x7ff) - 1022
	f1 := math.Float64frombits(bits&^(0x7ff<<52) | 1022<<52)
	if f1 < math.Sqrt2/2 {
		f1 *= 2
		k--
	}
	f := f1 - 1
	s := f / (2 + f)
	s2 := s * s
	s4 := s2 * s2
	t1 := float64(s2 * (l1 + float64(s4*(l3+float64(s4*(l5+float64(s4*l7)))))))
	t2 := float64(s4 * (l2 + float64(s4*(l4+float64(s4*l6)))))
	r := t1 + t2
	hfsq := float64(0.5 * f * f)
	fk := float64(k)
	return float64(fk*ln2Hi) - ((hfsq - (float64(s*(hfsq+r)) + float64(fk*ln2Lo))) - f)
}

// expo draws from the exponential distribution with mean 1.
func expo(rng *rand.Rand) float64 {
	return -ln(1 - rng.Float64())
}
