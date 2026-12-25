package main

import (
	"math"
	"sync"
)

// hz_land_params is where a real thumb lands on a button. Fitted to the repeated button taps of the in game
// and circle captures (several hundred landings on the same few buttons): the spread is about 16 px along x
// and 13.5 px along y, radial p50/p75/p90/p95 = 14.5/22/33/40 px, heavier tailed than a normal (kurtosis ~4),
// and one landing leans toward the previous one on the same button (lag 1 correlation 0.41).
// The old mapper offset was a whole pixel uniform in [-10, 9], sd 5.7, about 2.5 times too tight.
type hz_land_params struct {
	Scale   float64 // 0 = the legacy uniform offset, 1 = the measured spread
	SdX     float64 // px, the core sd along x
	Aspect  float64 // sd along y relative to x
	Tail    float64 // share of landings drawn from the wide part of the mixture
	TailMul float64 // sd multiplier of the wide part
	Cap     float64 // px, no landing is further from the button centre than this
	Rho     float64 // correlation with the previous landing on the same button
	// PointerScale is the share of that spread the vpointer click uses: the pointer aims at small things.
	PointerScale float64
}

func hz_land_defaults() hz_land_params {
	return hz_land_params{Scale: 1, SdX: 16, Aspect: 0.85, Tail: 0.35, TailMul: 1.4, Cap: 50, Rho: 0.41, PointerScale: 0.5}
}

// hz_lander hands out landing offsets, one correlated series per key.
type hz_lander struct {
	mu   sync.Mutex
	r    *hz_rng
	p    hz_land_params
	last map[string][2]float64 // previous standard normal pair of each key
}

func hz_new_lander(seed uint64, p hz_land_params) *hz_lander {
	return &hz_lander{r: hz_new_rng(seed ^ 0x6c616e64), p: p, last: map[string][2]float64{}}
}

// hz_land_offset is the pure part: the offset in px for the standard normal pair z and the mixture draw u.
func hz_land_offset(p hz_land_params, zx, zy, u float64) (float64, float64) {
	// the narrow part is scaled so that the mixture keeps variance SdX^2
	wide := p.TailMul
	narrow := 1.0
	if p.Tail > 0 && p.Tail < 1 && p.Tail*wide*wide < 1 {
		narrow = math.Sqrt((1 - p.Tail*wide*wide) / (1 - p.Tail))
	}
	s := narrow
	if u < p.Tail {
		s = wide
	}
	x := p.Scale * p.SdX * s * zx
	y := p.Scale * p.SdX * p.Aspect * s * zy
	if p.Cap > 0 {
		if d := math.Hypot(x, y); d > p.Cap*p.Scale {
			x, y = x*p.Cap*p.Scale/d, y*p.Cap*p.Scale/d
		}
	}
	return x, y
}

// offset returns the landing offset in px of the next touch down on key.
func (l *hz_lander) offset(key string) (float64, float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	prev := l.last[key]
	k := math.Sqrt(1 - l.p.Rho*l.p.Rho)
	z := [2]float64{l.p.Rho*prev[0] + k*l.r.norm(), l.p.Rho*prev[1] + k*l.r.norm()}
	l.last[key] = z
	return hz_land_offset(l.p, z[0], z[1], l.r.f64())
}
