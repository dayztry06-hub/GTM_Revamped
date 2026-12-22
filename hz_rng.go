package main

import "math"

// xorshift128+ (Vigna), seeded through splitmix64. Not goroutine safe:
// every gesture gets its own generator through fork().
type hz_rng struct {
	s0, s1    uint64
	spare     float64
	has_spare bool
}

func hz_splitmix(x *uint64) uint64 {
	*x += 0x9e3779b97f4a7c15
	z := *x
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func hz_new_rng(seed uint64) *hz_rng {
	sm := seed
	r := &hz_rng{s0: hz_splitmix(&sm), s1: hz_splitmix(&sm)}
	if r.s0 == 0 && r.s1 == 0 {
		r.s1 = 1
	}
	return r
}

func (r *hz_rng) u64() uint64 {
	x, y := r.s0, r.s1
	r.s0 = y
	x ^= x << 23
	r.s1 = x ^ y ^ (x >> 17) ^ (y >> 26)
	return r.s1 + y
}

// f64 returns a float in [0,1).
func (r *hz_rng) f64() float64 { return float64(r.u64()>>11) * (1.0 / 9007199254740992.0) }

func (r *hz_rng) uni(lo, hi float64) float64 { return lo + (hi-lo)*r.f64() }

// norm returns a standard normal (Marsaglia polar).
func (r *hz_rng) norm() float64 {
	if r.has_spare {
		r.has_spare = false
		return r.spare
	}
	for {
		u := 2*r.f64() - 1
		v := 2*r.f64() - 1
		s := u*u + v*v
		if s > 0 && s < 1 {
			m := math.Sqrt(-2 * math.Log(s) / s)
			r.spare, r.has_spare = v*m, true
			return u * m
		}
	}
}

func (r *hz_rng) lognorm(mu, sigma float64) float64 { return math.Exp(mu + sigma*r.norm()) }

func (r *hz_rng) fork() *hz_rng { return hz_new_rng(r.u64()) }

// hz_trunc draws from f until the value lies in [lo,hi]. Rejection keeps the
// shape of the distribution; plain clamping would stack a point mass on the
// bounds. After 32 failed tries it clamps so it can never loop forever.
func hz_trunc(lo, hi float64, f func() float64) float64 {
	var v float64
	for i := 0; i < 32; i++ {
		if v = f(); v >= lo && v <= hi {
			return v
		}
	}
	return math.Max(lo, math.Min(hi, v))
}

func hz_clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }
