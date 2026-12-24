package main

import (
	"math"
	"testing"
)

func TestHzMicroDwellBoundAndSmoothness(t *testing.T) {
	r := hz_new_rng(3)
	p := hz_micro_tuned
	for i := 0; i < 2000; i++ {
		m := hz_new_micro(r.fork(), p, 1)
		var px, py float64
		for tm := 0.0; tm < 4000; tm += 8.333 {
			x, y := m.at(tm)
			if tm < p.DwellMin-1e-9 && (x != 0 || y != 0) {
				t.Fatalf("touch %d moved at %.1f ms, before the %.1f ms dwell", i, tm, p.DwellMin)
			}
			if d := math.Hypot(x, y); d > p.Bound+1e-6 {
				t.Fatalf("touch %d went %.1f px from the landing, bound %.1f", i, d, p.Bound)
			}
			if step := math.Hypot(x-px, y-py); step > 15 { // real p99 4.9 px per frame; the fitted slides take 96 ms or more, no jump
				t.Fatalf("touch %d jumped %.1f px in one frame", i, step)
			}
			px, py = x, y
		}
	}
}

func TestHzMicroScaleZeroFreezes(t *testing.T) {
	m := hz_new_micro(hz_new_rng(1), hz_micro_tuned, 0)
	for tm := 0.0; tm < 3000; tm += 10 {
		if x, y := m.at(tm); x != 0 || y != 0 {
			t.Fatal("DRIFT_SCALE 0 must freeze the touch")
		}
	}
}

// Real taps (n 633): p5/p50/p90/p95 = 57/83/124/200 ms.
func TestHzTapDurationHasTheRealTail(t *testing.T) {
	prof := hz_real_profile(t)
	p, _, _ := hz_build_params("competitive", prof, nil)
	r := hz_new_rng(8)
	var d []float64
	for i := 0; i < 20000; i++ {
		d = append(d, hz_sample_plan(r, &p, p.Click, 1, 0).contact)
	}
	t.Logf("tap contact p5 %.0f p50 %.0f p90 %.0f p95 %.0f p99 %.0f", hz_pct(d, 0.05), hz_pct(d, 0.5), hz_pct(d, 0.9), hz_pct(d, 0.95), hz_pct(d, 0.99))
	if m := hz_pct(d, 0.5); m < 78 || m > 100 {
		t.Errorf("median %.0f", m)
	}
	if q := hz_pct(d, 0.95); q < 150 || q > 240 {
		t.Errorf("p95 %.0f ms, real 200", q)
	}
	if hz_pct(d, 0.999) > 330 {
		t.Errorf("tail past the cap")
	}
}
