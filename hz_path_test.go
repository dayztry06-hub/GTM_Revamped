package main

import (
	"math"
	"math/rand"
	"sort"
	"testing"
)

func simPct(v []float64, q float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return s[int(q*float64(len(s)-1))]
}

// The ruler lines and the octagon of the straight chain (the complaint that started hz_path.go),
// measured on the production stick chain driven by keyboard patterns.
func simStraightShare(xs, ys []float64, win int) float64 {
	n, straight := 0, 0
	for i := 0; i+win < len(xs); i += win / 2 {
		x0, y0, x1, y1 := xs[i], ys[i], xs[i+win], ys[i+win]
		ch := math.Hypot(x1-x0, y1-y0)
		if ch < 40 {
			continue
		}
		dev := 0.0
		for j := i; j <= i+win; j++ {
			dev = math.Max(dev, math.Abs((x1-x0)*(y0-ys[j])-(x0-xs[j])*(y1-y0))/ch)
		}
		n++
		if dev < 0.03*ch {
			straight++
		}
	}
	if n == 0 {
		return 0
	}
	return float64(straight) / float64(n)
}

func simShapeStats(scale float64, seed int64) (stray, bow, ring float64) {
	rand.Seed(seed)
	var strayV, bowV, ringV []float64
	scn := simScenarios()
	for run := 0; run < 24; run++ {
		// strafe: the vertical wander of a left right line
		_, _, ys := simRun(scn["strafe"](), scale, 3, true)
		lo, hi := math.Inf(1), math.Inf(-1)
		for _, y := range ys[40:] {
			lo, hi = math.Min(lo, y), math.Max(hi, y)
		}
		strayV = append(strayV, hi-lo)
		// forward and back: the sideways bow of an up down line
		_, xs, _ := simRun(scn["fwdback"](), scale, 3, true)
		lo, hi = math.Inf(1), math.Inf(-1)
		for _, x := range xs[40:] {
			lo, hi = math.Min(lo, x), math.Max(hi, x)
		}
		bowV = append(bowV, hi-lo)
		// circle: share of 12 frame windows (100 ms) that run as a ruler line, the sides of the octagon
		_, cx, cy := simRun(scn["circle"](), scale, 3, true)
		ringV = append(ringV, simStraightShare(cx[40:], cy[40:], 12))
	}
	return simPct(strayV, .5), simPct(bowV, .5), simPct(ringV, .5)
}

func TestHzPathBreaksTheRulerAndTheOctagon(t *testing.T) {
	s0, b0, r0 := simShapeStats(0, 3)
	s1, b1, r1 := simShapeStats(1, 3)
	t.Logf("path off: strafe stray %.1f px, fwd/back bow %.1f px, straight share of the circle %.2f", s0, b0, r0)
	t.Logf("path on : strafe stray %.1f px, fwd/back bow %.1f px, straight share of the circle %.2f", s1, b1, r1)
	if s0 > 4 || b0 > 4 {
		t.Errorf("the straight chain is expected to be a ruler line (stray %.1f, bow %.1f)", s0, b0)
	}
	if s1 < 20 {
		t.Errorf("strafe stray %.1f px, a real strafe lens is 40 to 90 px high", s1)
	}
	if b1 < 25 {
		t.Errorf("forward back bow %.1f px, real sweeps bow by 25 px and more", b1)
	}
	if r0 < 0.25 || r1 > 0.6*r0 {
		t.Errorf("straight share of the circle %.2f (off %.2f): path on must break the octagon sides", r1, r0)
	}
}

func TestHzPathOffByDefaultInTheWalker(t *testing.T) {
	var a, b wheel_walker
	k, c := wheel_spring_for(wheel_settle_ms)
	a.spring.k, a.spring.c, b.spring.k, b.spring.c = k, c, k, c
	b.path.set(0, 0)
	lx, ly, mx, my := int32(300), int32(800), int32(300), int32(800)
	for i := 0; i < 100; i++ {
		var ax, ay, bx, by int32
		lx, ly, ax, ay, _ = a.tick(lx, ly, 300, 800, 300+230, 800, true, 0)
		mx, my, bx, by, _ = b.tick(mx, my, 300, 800, 300+230, 800, true, 0)
		if ax != bx || ay != by {
			t.Fatalf("tick %d: zero value %d:%d, scale 0 %d:%d", i, ax, ay, bx, by)
		}
	}
}

func TestHzPathHoldStaysNearTheKey(t *testing.T) {
	// aim error and wander are bounded: a held W never leaves a 17 degree cone nor 15% of its reach
	rand.Seed(5)
	for run := 0; run < 40; run++ {
		var w wheel_walker
		k, c := wheel_spring_for(wheel_settle_ms)
		w.spring.k, w.spring.c = k, c
		w.set_tau(wheel_rise_tau_ms)
		w.set_tail(wheel_tail_tau_ms, wheel_tail_mix)
		w.path.set(1, 3)
		lx, ly := int32(430), int32(1308)
		for i := 0; i < 500; i++ {
			lx, ly, _, _, _ = w.tick(lx, ly, 430, 1308, 430+230, 1308, true, 0.3)
			if i < 150 {
				continue
			}
			dx, dy := w.fx-430, w.fy-1308
			ang := math.Atan2(-dy, dx) * 180 / math.Pi
			r := math.Hypot(dx, dy)
			if math.Abs(ang) > 18 || r < 230*0.8 || r > 230*1.2 {
				t.Fatalf("run %d tick %d: angle %.1f deg, radius %.0f", run, i, ang, r)
			}
		}
	}
}

func TestHzPathConfigKeys(t *testing.T) {
	p := hz_default_params()
	if p.WheelPathScale != 1 || p.WheelPathLean != 2 {
		t.Fatalf("defaults %v %v", p.WheelPathScale, p.WheelPathLean)
	}
	var legacy []string
	hz_apply_config(&p, map[string]any{"WHEEL_MOTION": map[string]any{"PATH_SCALE": 0.5, "PATH_LEAN_DEG": 6.0}}, &legacy)
	if p.WheelPathScale != 0.5 || p.WheelPathLean != 6 {
		t.Fatalf("config %v %v", p.WheelPathScale, p.WheelPathLean)
	}
	if err := hz_check(&p); err != nil {
		t.Fatal(err)
	}
	if m := hz_new_wheel_motion(p); m.path != 0.5 || m.lean != 6 {
		t.Fatalf("motion %v %v", m.path, m.lean)
	}
	p.WheelPathScale = 3
	if hz_check(&p) == nil {
		t.Error("PATH_SCALE 3 must fail")
	}
}

// simCircleStats runs a circle of the given pace through the stick chain and measures the turns after the first:
// the speed ripple (sd over mean of the frame to frame travel), the reach (median distance from the centre of the loop)
// and the tilt of the long axis of the loop.
func simCircleStats(scale float64, per float64, seed int64) (spcv, reach, ecc float64) {
	rand.Seed(seed)
	var sv, rv, ev []float64
	for run := 0; run < 16; run++ {
		_, xs, ys := simRun(simCircle(5, run%2 == 0, simDur(per, per*0.1, per*0.5)), scale, 2, true)
		n := int(8 * per * 1.0 * 120 / 1000) // frames of one turn
		xs, ys = xs[n:], ys[n:]
		var cx, cy float64
		for i := range xs {
			cx += xs[i]
			cy += ys[i]
		}
		cx, cy = cx/float64(len(xs)), cy/float64(len(ys))
		var sp []float64
		for i := 1; i < len(xs); i++ {
			sp = append(sp, math.Hypot(xs[i]-xs[i-1], ys[i]-ys[i-1]))
		}
		var m, v float64
		for _, s := range sp {
			m += s
		}
		m /= float64(len(sp))
		for _, s := range sp {
			v += (s - m) * (s - m)
		}
		sv = append(sv, math.Sqrt(v/float64(len(sp)))/m)
		var rs []float64
		var sxx, syy, sxy float64
		for i := range xs {
			dx, dy := xs[i]-cx, ys[i]-cy
			rs = append(rs, math.Hypot(dx, dy))
			sxx, syy, sxy = sxx+dx*dx, syy+dy*dy, sxy+dx*dy
		}
		rv = append(rv, simPct(rs, .5))
		tr, det := sxx+syy, sxx*syy-sxy*sxy
		l1, l2 := tr/2+math.Sqrt(tr*tr/4-det), tr/2-math.Sqrt(tr*tr/4-det)
		ev = append(ev, 1-math.Sqrt(l2/l1))
	}
	return simPct(sv, .5), simPct(rv, .5), simPct(ev, .5)
}

// A slow circle of keys used to be eight jumps and stops (speed sd 0.67 of the mean). A thumb's own circles
// have a speed sd of 0.27 to 0.40 (300 s of capture, 117 turns), a loop of 0.8 to 1.0 of the range and an egg
// that is at least a little oval.
func TestHzPathCircleGlidesLikeAThumb(t *testing.T) {
	for _, c := range []struct {
		name         string
		per          float64
		minSp, maxSp float64
	}{{"slow", 215, 0.15, 0.45}, {"normal", 125, 0.15, 0.45}} {
		off, _, _ := simCircleStats(0, c.per, 3)
		sp, reach, ecc := simCircleStats(1, c.per, 3)
		t.Logf("%s: speed sd off %.2f on %.2f, reach %.0f px, ellipse %.3f", c.name, off, sp, reach, ecc)
		if sp < c.minSp || sp > c.maxSp {
			t.Errorf("%s: speed sd %.2f outside %.2f..%.2f (off %.2f)", c.name, sp, c.minSp, c.maxSp, off)
		}
		if reach < 0.7*float64(simRange) || reach > 1.05*float64(simRange) {
			t.Errorf("%s: reach %.0f px of a %d px range", c.name, reach, simRange)
		}
		if ecc < 0.04 {
			t.Errorf("%s: loop is too round (ellipse %.3f), a real thumb is at 0.08 to 0.17", c.name, ecc)
		}
	}
}
