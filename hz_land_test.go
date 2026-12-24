package main

import (
	"math"
	"sort"
	"testing"
)

func TestHzLandingMatchesRealSpread(t *testing.T) {
	l := hz_new_lander(5, hz_land_defaults())
	n := 120000
	xs, ys, rs := make([]float64, n), make([]float64, n), make([]float64, n)
	for i := 0; i < n; i++ {
		xs[i], ys[i] = l.offset("a")
		rs[i] = math.Hypot(xs[i], ys[i])
	}
	sd := func(v []float64) float64 {
		var s, q float64
		for _, x := range v {
			s += x
			q += x * x
		}
		m := s / float64(len(v))
		return math.Sqrt(q/float64(len(v)) - m*m)
	}
	if sx, sy := sd(xs), sd(ys); sx < 14.5 || sx > 17 || sy < 12 || sy > 14.5 {
		t.Fatalf("sd x %.2f y %.2f, real 15..16 / 11.5..16.5 px", sx, sy)
	}
	sort.Float64s(rs)
	want := map[float64][2]float64{0.5: {13, 16}, 0.75: {20, 24.5}, 0.9: {30, 36}, 0.95: {36, 43}}
	for q, w := range want {
		if v := rs[int(q*float64(n))]; v < w[0] || v > w[1] {
			t.Fatalf("radial p%.0f %.1f px, want %.0f..%.0f", q*100, v, w[0], w[1])
		}
	}
	if rs[n-1] > 50.001 {
		t.Fatalf("cap broken: %.1f", rs[n-1])
	}
	// lag 1 correlation inside one key, none between keys
	var c, v float64
	for i := 1; i < n; i++ {
		c += xs[i] * xs[i-1]
		v += xs[i] * xs[i]
	}
	if r := c / v; r < 0.32 || r > 0.48 {
		t.Fatalf("lag 1 correlation %.2f, real 0.41", r)
	}
	var k4, k2 float64
	for _, x := range xs {
		k4 += x * x * x * x
		k2 += x * x
	}
	if k := k4 / float64(n) / math.Pow(k2/float64(n), 2); k < 3.3 || k > 6 {
		t.Fatalf("kurtosis %.2f, real ~4", k)
	}
}

func TestHzLandingOffIsLegacyAndKeysAreIndependent(t *testing.T) {
	p := hz_land_defaults()
	p.Scale = 0
	if x, y := hz_land_offset(p, 1.3, -0.7, 0.1); x != 0 || y != 0 {
		t.Fatalf("scale 0 must give no humanized offset, got %v %v", x, y)
	}
	l := hz_new_lander(9, hz_land_defaults())
	a1, _ := l.offset("a")
	b1, _ := l.offset("b")
	if a1 == b1 {
		t.Fatal("two keys got the same first landing")
	}
}
