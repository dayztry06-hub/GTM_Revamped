package main

import (
	"math"
	"sort"
	"sync"
	"testing"
	"time"
)

func hz_med(a []float64) float64 {
	b := append([]float64(nil), a...)
	sort.Float64s(b)
	return b[len(b)/2]
}

// scroll_stats runs n swipes of length d and returns the median contact time (first to last frame in ms), dwell
// (ms the finger sat still), mean speed and the share of swipes whose arc bows to -x.
func scroll_stats(d, energy float64, n int) (dur, dwell, speed, left float64) {
	p := hz_default_params()
	r := hz_new_rng(21)
	var durs, dws, sps []float64
	nl := 0
	for i := 0; i < n; i++ {
		ss, _ := hz_gen_scroll(r.fork(), &p, 1, d, energy, -1)
		last := len(ss) - 2 // last frame before the release frame
		durs = append(durs, ss[last].at)
		i0 := 0
		for i0 < last && math.Hypot(ss[i0+1].dx-ss[0].dx, ss[i0+1].dy-ss[0].dy) < 0.4 {
			i0++
		}
		dws = append(dws, ss[i0].at)
		sps = append(sps, d/(ss[last].at-ss[i0].at))
		minx := 0.0
		for _, s := range ss {
			minx = math.Min(minx, s.dx)
		}
		if minx < -0.5 {
			nl++
		}
	}
	return hz_med(durs), hz_med(dws), hz_med(sps), float64(nl) / float64(n)
}

// The medians of the real capture (860 swipes): D 92 -> contact 107 ms, dwell 66 ms, 2.1 px/ms; D 199 -> 91, 41, 4.0;
// D 355 -> 83, 24, 6.0; D 490 flicks -> 67, 8, 10.6 (energy 1).
func TestHzScrollMatchesRealSwipes(t *testing.T) {
	for _, c := range []struct {
		d, e, dur, dwell, speed float64
	}{{92, 0, 107, 66, 2.1}, {199, 0, 91, 41, 4.0}, {355, 0, 83, 24, 6.0}, {490, 1, 70, 12, 9.5}} {
		dur, dwell, speed, left := scroll_stats(c.d, c.e, 400)
		t.Logf("D %.0f: contact %.0f ms (real %.0f) dwell %.0f (real %.0f) speed %.1f (real %.1f) arc left %.2f", c.d, dur, c.dur, dwell, c.dwell, speed, c.speed, left)
		if math.Abs(dur-c.dur) > 0.25*c.dur || math.Abs(speed-c.speed) > 0.25*c.speed || math.Abs(dwell-c.dwell) > 0.4*c.dwell+8 {
			t.Errorf("D %.0f too far from the capture", c.d)
		}
		if left < 0.9 {
			t.Errorf("D %.0f: only %.2f of the arcs bow to -x, the real thumb bows left in 98%%", c.d, left)
		}
	}
}

// the last four frames fall while the finger still moves: real swipes end on TOUCH_MAJOR 3 (median) against a level of 7.
func TestHzScrollTouchMajorFallsIntoTheLift(t *testing.T) {
	p := hz_default_params()
	r := hz_new_rng(15)
	var last, mid []float64
	for i := 0; i < 400; i++ {
		ss, _ := hz_gen_scroll(r.fork(), &p, 1, 150+250*r.f64(), 0, -1)
		n := len(ss) - 2
		last = append(last, float64(ss[n].major))
		var s float64
		for _, x := range ss[2 : n-3] {
			s += float64(x.major)
		}
		mid = append(mid, s/float64(n-4))
	}
	if l, m := hz_med(last), hz_med(mid); l > 0.7*m || m < 5 || m > 9 {
		t.Errorf("last frame %.1f against a level of %.1f, the capture has 3 against 7.2", l, m)
	}
}

func TestHzScrollSwipeFrames(t *testing.T) {
	p := hz_default_params()
	r := hz_new_rng(3)
	for i := 0; i < 300; i++ {
		d := 60 + 500*r.f64()
		dirn := 1.0
		if i%2 == 0 {
			dirn = -1
		}
		ss, _ := hz_gen_scroll(r.fork(), &p, 1, d, float64(i%2), dirn)
		if ss[0].kind != TouchActionRequire || ss[len(ss)-1].kind != TouchActionRelease {
			t.Fatal("a swipe starts with a touch down and ends with a release")
		}
		if math.Abs(ss[len(ss)-1].dy-dirn*d) > 0.01 {
			t.Fatalf("lands %.1f px from the start, want %.1f", ss[len(ss)-1].dy, dirn*d)
		}
		prev := 0.0
		for k, s := range ss {
			if k > 0 {
				if dt := s.at - ss[k-1].at; dt < 7 || dt > 10 {
					t.Fatalf("frame %d is %.2f ms after the last, the panel runs at 8.33", k, dt)
				}
			}
			if dirn*(s.dy-prev) < -1e-9 {
				t.Fatalf("frame %d moves back against the swipe", k)
			}
			prev = s.dy
			if k < len(ss)-1 && (s.major < 1 || float64(s.major) > p.MajorAxisMax) {
				t.Fatalf("frame %d TOUCH_MAJOR %d", k, s.major)
			}
		}
	}
}

// short swipes slow into the lift, long ones and flicks lift while still accelerating (vend/vmean 0.55 against 1.3..1.6).
func TestHzScrollLiftsLikeTheThumb(t *testing.T) {
	p := hz_default_params()
	r := hz_new_rng(8)
	eb := func(d, e float64) float64 {
		var v []float64
		for i := 0; i < 300; i++ {
			ss, _ := hz_gen_scroll(r.fork(), &p, 1, d, e, 1)
			n := len(ss) - 2
			vend := math.Abs(ss[n].dy-ss[n-1].dy) / (ss[n].at - ss[n-1].at)
			i0 := 0
			for i0 < n && math.Abs(ss[i0+1].dy) < 0.4 {
				i0++
			}
			v = append(v, vend/(d/(ss[n].at-ss[i0].at)))
		}
		return hz_med(v)
	}
	if s, l := eb(92, 0), eb(355, 0); s > 0.9 || l < 1.2 {
		t.Errorf("end speed over mean speed: short %.2f (real 0.55), long %.2f (real 1.5)", s, l)
	}
}

func TestHzScrollDistanceRisesWithNotches(t *testing.T) {
	h := hz_new_engine(4, hz_default_params(), nil, nil)
	r := hz_new_rng(5)
	var prev float64
	for n := 1; n <= 8; n++ {
		var ds []float64
		for i := 0; i < 301; i++ {
			ds = append(ds, h.scroll_dist(r, n))
		}
		m := hz_med(ds)
		t.Logf("%d notches -> median %.0f px", n, m)
		if m <= prev {
			t.Fatalf("%d notches scroll %.0f px, %d scrolled %.0f", n, m, n-1, prev)
		}
		prev = m
	}
}

func TestHzScrollPlanChainsAndStaysInTheWindow(t *testing.T) {
	h := hz_new_engine(6, hz_default_params(), nil, nil)
	r := hz_new_rng(9)
	win := hz_rect{1500, 500, 1900, 1100}
	t0 := time.Unix(1000, 0)
	first := h.scroll_decide(r, 2, 1, 1700, 800, win, 1, t0)
	if first.chained || first.energy != 0 {
		t.Fatal("the first swipe is a single one")
	}
	h.sc.mu.Lock()
	h.sc.last_end = t0.Add(120 * time.Millisecond)
	h.sc.mu.Unlock()
	next := h.scroll_decide(r, 2, 1, 1700, 800, win, 1, t0.Add(150*time.Millisecond))
	if !next.chained || next.energy != 1 {
		t.Fatal("a swipe 30 ms after the last lift continues the chain at flick energy")
	}
	if gap := next.start.Sub(t0.Add(120 * time.Millisecond)); gap < 70*time.Millisecond || gap > 300*time.Millisecond {
		t.Fatalf("chain gap %v, the capture has 120..170 ms", gap)
	}
	for i := 0; i < 500; i++ {
		dirn := float64(1 - 2*(i%2))
		p := h.scroll_decide(r, 1+i%7, dirn, 1700, 800, win, 1, t0.Add(time.Duration(i)*10*time.Second))
		end := p.base.y + dirn*p.d
		if p.base.y < win.y0-0.001 || p.base.y > win.y1+0.001 || end < win.y0-0.001 || end > win.y1+0.001 || p.base.x < win.x0 || p.base.x > win.x1 {
			t.Fatalf("swipe %d runs outside the window: from %.0f to %.0f at x %.0f", i, p.base.y, end, p.base.x)
		}
	}
}

// startx_sd: the start x spread around the centre is 17 px (capture p16..p50) with a lag 1 correlation near 0.4.
func TestHzScrollStartSpread(t *testing.T) {
	h := hz_new_engine(7, hz_default_params(), nil, nil)
	r := hz_new_rng(10)
	t0 := time.Unix(5000, 0)
	var xs []float64
	for i := 0; i < 3000; i++ {
		p := h.scroll_decide(r, 3, -1, 1700, 800, hz_rect{}, 1, t0.Add(time.Duration(i)*10*time.Second))
		xs = append(xs, p.base.x-1700)
	}
	var s, s2, c float64
	for i, x := range xs {
		s, s2 = s+x, s2+x*x
		if i > 0 {
			c += x * xs[i-1]
		}
	}
	n := float64(len(xs))
	sd := math.Sqrt(s2/n - (s/n)*(s/n))
	rho := c / s2
	t.Logf("start x sd %.1f lag1 %.2f", sd, rho)
	if sd < 13 || sd > 19 || rho < 0.3 || rho > 0.55 {
		t.Errorf("start x sd %.1f rho %.2f", sd, rho)
	}
}

// engine: three notches in a burst are one swipe, a lone notch a short one, and notches during a swipe chain after it.
func TestHzScrollNotchesBecomeSwipes(t *testing.T) {
	rec := &hz_rec{t0: time.Now()}
	h := hz_new_engine(12, hz_default_params(), rec, nil)
	win := hz_rect{0, 0, 2560, 1600}
	for i := 0; i < 3; i++ {
		h.scroll_notch(-1, 1700, 800, win, 1)
		time.Sleep(4 * time.Millisecond)
	}
	time.Sleep(450 * time.Millisecond)
	h.scroll_notch(1, 1700, 800, win, 1)
	time.Sleep(600 * time.Millisecond)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var swipes [][2]float64 // y of the down and the last move
	var cur [2]float64
	open := false
	for _, e := range rec.ev {
		switch e.kind {
		case "down":
			cur, open = [2]float64{e.y, e.y}, true
		case "move":
			cur[1] = e.y
		case "up":
			if open {
				swipes = append(swipes, cur)
			}
			open = false
		}
	}
	if len(swipes) != 2 {
		t.Fatalf("%d swipes from 4 notches in two bursts, want 2: %v", len(swipes), swipes)
	}
	if d := swipes[0][1] - swipes[0][0]; d > -150 {
		t.Errorf("three wheel up notches moved the finger %.0f px, want a swipe up of 200..400", d)
	}
	if d := swipes[1][1] - swipes[1][0]; d < 40 || d > 200 {
		t.Errorf("one notch moved the finger %.0f px, want a short swipe down", d)
	}
}

// notches that arrive while a swipe is under way queue up and play as the next swipe, a gap after the lift.
func TestHzScrollQueuedNotchesChain(t *testing.T) {
	rec := &hz_rec{t0: time.Now()}
	h := hz_new_engine(13, hz_default_params(), rec, nil)
	win := hz_rect{0, 0, 2560, 1600}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 24; i++ { // a wheel spin: 24 notches over 360 ms
			h.scroll_notch(-1, 1700, 800, win, 1)
			time.Sleep(15 * time.Millisecond)
		}
	}()
	wg.Wait()
	time.Sleep(900 * time.Millisecond)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var downs, ups []float64
	for _, e := range rec.ev {
		switch e.kind {
		case "down":
			downs = append(downs, e.at)
		case "up":
			ups = append(ups, e.at)
		}
	}
	if len(downs) < 2 || len(downs) != len(ups) {
		t.Fatalf("%d downs, %d ups: a long spin should chain several swipes", len(downs), len(ups))
	}
	for i := 1; i < len(downs); i++ {
		if g := downs[i] - ups[i-1]; g < 60 {
			t.Errorf("swipe %d starts %.0f ms after the last lift, the capture never goes below 117", i, g)
		}
	}
}

func TestHzScrollConfigBlock(t *testing.T) {
	blk := map[string]any{"SCROLL": map[string]any{"COLLECT_MS": 45.0, "SPEED_SCALE": 1.25, "GAP_MS": 160.0, "NOTCH_PX": []any{80.0, 160.0, 240.0, 320.0, 400.0, 480.0}}}
	p, _, err := hz_build_params("full", nil, blk)
	if err != nil {
		t.Fatal(err)
	}
	if p.Scroll.CollectMs != 45 || p.Scroll.SpeedScale != 1.25 || p.Scroll.GapMed != 160 || p.Scroll.NotchPx[5] != 480 {
		t.Fatalf("SCROLL block not applied: %+v", p.Scroll)
	}
	for name, bad := range map[string]map[string]any{
		"speed":   {"SPEED_SCALE": 9.0},
		"notch":   {"NOTCH_PX": []any{300.0, 200.0, 240.0, 320.0, 400.0, 480.0}},
		"gap":     {"GAP_MS": 5.0},
		"collect": {"COLLECT_MS": 900.0},
	} {
		if _, _, err := hz_build_params("full", nil, map[string]any{"SCROLL": bad}); err == nil {
			t.Errorf("%s: a bad SCROLL value was accepted", name)
		}
	}
	if d := hz_default_params().Scroll; !d.Enabled || d.SpeedScale != 1 {
		t.Fatalf("defaults: %+v", d)
	}
}

func TestHzScrollWheelKeys(t *testing.T) {
	for k, want := range map[string]bool{"REL_WHEEL_UP": true, "REL_WHEEL_DOWN": true, "REL_HWHEEL_UP": false, "BTN_LEFT": false, "": false} {
		if hz_is_scroll_wheel_key(k) != want {
			t.Errorf("%q: want %v", k, want)
		}
	}
}
