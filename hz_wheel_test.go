package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func test_wheel_motion() *hz_wheel_motion {
	m := hz_new_wheel_motion(hz_default_params())
	return &m
}

// keyAt is one scripted key state: from ms on, the net direction is zero or not.
type keyAt struct {
	ms   int
	zero bool
}

// run_gate walks the gate with a 4 ms tick over a script and returns, per tick,
// the state and the first tick of every lift.
func run_gate(m *hz_wheel_motion, script []keyAt, total_ms int, enabled bool) (states []int, lifts []int) {
	var g wheel_grace
	t0 := time.Unix(1000, 0)
	down := true
	zero := false
	si := 0
	for ms := 0; ms < total_ms; ms += 4 {
		for si < len(script) && script[si].ms <= ms {
			zero = script[si].zero
			si++
		}
		r := g.step(t0.Add(time.Duration(ms)*time.Millisecond), zero, down, enabled, m)
		states = append(states, r.state)
		if r.state == gate_lift && down {
			lifts = append(lifts, ms)
			down = false // the loop releases the touch on a lift
		}
		if r.state == gate_hold && !down {
			down = true // a new touch is created when a key comes back after a lift
		}
	}
	return
}

// S up then D down 40 ms later (the strafe flip): one finger stays down.
func TestHzGraceKeepsTouchThroughStrafeFlip(t *testing.T) {
	m := test_wheel_motion()
	for n := 0; n < 300; n++ {
		_, lifts := run_gate(m, []keyAt{{0, false}, {500, true}, {540, false}}, 1200, true)
		if len(lifts) != 0 {
			t.Fatalf("trial %d: the touch lifted at %v ms during a 40 ms flip (grace min is %.0f)", n, lifts, m.gmin)
		}
	}
	// the other key goes down before the first one is up: net zero for a moment
	for n := 0; n < 100; n++ {
		_, lifts := run_gate(m, []keyAt{{0, false}, {300, true}, {330, false}}, 900, true)
		if len(lifts) != 0 {
			t.Fatalf("overlap flip lifted at %v", lifts)
		}
	}
}

// A real stop: no key for longer than the grace lifts the touch, inside the window.
func TestHzGraceLiftsAfterTheWindow(t *testing.T) {
	m := test_wheel_motion()
	var after []float64
	for n := 0; n < 500; n++ {
		_, lifts := run_gate(m, []keyAt{{0, false}, {500, true}}, 1500, true)
		if len(lifts) != 1 {
			t.Fatalf("trial %d: %d lifts", n, len(lifts))
		}
		after = append(after, float64(lifts[0]-500))
	}
	lo, hi := hz_pct(after, 0), hz_pct(after, 1)
	t.Logf("lift after the last key went up: min %.0f p50 %.0f max %.0f ms (window %.0f..%.0f, mean %.0f)", lo, hz_pct(after, 0.5), hi, m.gmin, m.gmax, m.gmean)
	if lo < m.gmin-4 || hi > m.gmax+4 {
		t.Errorf("lift outside the window")
	}
	if math.Abs(hz_pct(after, 0.5)-m.gmean) > 15 {
		t.Errorf("median %.0f far from the mean %.0f", hz_pct(after, 0.5), m.gmean)
	}
	// a key that comes back after the longest grace is a new touch
	_, lifts := run_gate(m, []keyAt{{0, false}, {500, true}, {500 + int(m.gmax) + 100, false}}, 1500, true)
	if len(lifts) != 1 {
		t.Errorf("a late key must find the touch already lifted, lifts %v", lifts)
	}
}

// Grace off (max 0) and humanizer off both lift on the first tick, as before.
func TestHzGraceOffLiftsAtOnce(t *testing.T) {
	p := hz_default_params()
	p.GraceMax = 0
	m := hz_new_wheel_motion(p)
	if m.grace_on() {
		t.Fatal("grace on with max 0")
	}
	_, lifts := run_gate(&m, []keyAt{{0, false}, {500, true}}, 800, m.grace_on()) // the loop passes grace_on() as enabled
	if len(lifts) != 1 || lifts[0] != 500 {
		t.Errorf("grace off: lifts %v, want [500]", lifts)
	}
	_, lifts = run_gate(test_wheel_motion(), []keyAt{{0, false}, {500, true}}, 800, false)
	if len(lifts) != 1 || lifts[0] != 500 {
		t.Errorf("disabled gate: lifts %v, want [500]", lifts)
	}
}

// Speed: the held direction reaches 98.5% at the configured settle time without
// overshoot, and the return to the centre is faster still.
func TestHzWheelSettleSpeed(t *testing.T) {
	// the spring alone, with the pair that was the default before the rise lag (180 ms)
	const legacy_settle, legacy_return = 180.0, 110.0
	step := func(k, c float64, rng float64) (t98, over float64) {
		var s thumb_spring
		s.k, s.c = k, c
		s.follow(0, 0, 0)
		t98 = -1
		for i := 0; i < 500; i++ {
			_, y := s.follow(0, int32(rng), 0)
			if t98 < 0 && float64(y) >= 0.985*rng {
				t98 = float64(i+1) * 4 / 1000
			}
			over = math.Max(over, float64(y)-rng)
		}
		return
	}
	k, c := wheel_spring_for(legacy_settle)
	for _, rng := range []float64{128, 282} {
		t98, over := step(k, c, rng)
		t.Logf("spring alone, range %.0f: 98.5%% at %.3f s, overshoot %.2f px", rng, t98, over)
		if math.Abs(t98-legacy_settle/1000) > 0.03 {
			t.Errorf("range %.0f settles at %.3f s, want %.3f", rng, t98, legacy_settle/1000)
		}
		if over > 1.0 {
			t.Errorf("overshoot %.2f px", over)
		}
	}
	rk, rc := wheel_spring_for(legacy_return)
	t98, _ := step(rk, rc, 282)
	if t98 >= legacy_settle/1000 {
		t.Errorf("the return pair is not faster than the held direction")
	}
	// with the rise lag in front: no overshoot, 98% inside half a second
	for _, rng := range []int32{128, 282} {
		var w wheel_walker
		w.spring.k, w.spring.c = wheel_spring_for(wheel_settle_ms)
		w.set_tau(wheel_rise_tau_ms)
		w.set_tail(wheel_tail_tau_ms, wheel_tail_mix)
		cx, cy := int32(300), int32(800)
		lx, ly := cx, cy
		var t98, over float64
		t98 = -1
		for i := 0; i < 250; i++ {
			var py int32
			lx, ly, _, py, _ = w.tick(lx, ly, cx, cy, cx, cy-rng, true, 0)
			d := float64(cy - py)
			if t98 < 0 && d >= 0.98*float64(rng) {
				t98 = float64(i+1) * 4 / 1000
			}
			over = math.Max(over, d-float64(rng))
		}
		t.Logf("lag + spring, range %d: 98%% at %.3f s, overshoot %.2f px", rng, t98, over)
		if t98 < 0.25 || t98 > 0.5 {
			t.Errorf("range %d: 98%% at %.3f s", rng, t98)
		}
		if over > 1.5 {
			t.Errorf("range %d: overshoot %.2f px", rng, over)
		}
	}
}

// Sprint range: the sideways wander is a few pixels at every range and follows
// DRIFT_SCALE.WHEEL. It used to be 1 degree sd, which is 4.9 px sd at 282 px.
func TestHzSprintEndpointDrift(t *testing.T) {
	const cx, cy = int32(300), int32(800)
	for _, tc := range []struct {
		rng   int32
		scale float64
		max   float64
	}{{128, 0.3, 1.5}, {282, 0.3, 1.5}, {128, 1, 3.8}, {282, 1, 3.8}} {
		var w wheel_walker
		w.spring.k, w.spring.c = wheel_spring_for(wheel_settle_ms)
		w.set_tau(wheel_rise_tau_ms)
		w.set_tail(wheel_tail_tau_ms, wheel_tail_mix)
		lx, ly := cx, cy
		var lat, rad []float64
		for i := 0; i < 30*250; i++ {
			var px, py int32
			lx, ly, px, py, _ = w.tick(lx, ly, cx, cy, cx, cy-tc.rng, true, tc.scale)
			if i > 250 {
				lat = append(lat, float64(px-cx))
				rad = append(rad, float64(cy-py)-float64(tc.rng))
			}
		}
		lm, rm := 0.0, 0.0
		for i := range lat {
			lm, rm = math.Max(lm, math.Abs(lat[i])), math.Max(rm, math.Abs(rad[i]))
		}
		t.Logf("range %d scale %.1f: sideways sd %.2f max %.1f px, along sd %.2f max %.1f px", tc.rng, tc.scale, math.Sqrt(hz_var(lat)), lm, math.Sqrt(hz_var(rad)), rm)
		if lm > tc.max {
			t.Errorf("range %d scale %.1f: sideways wander reaches %.1f px, limit %.1f", tc.rng, tc.scale, lm, tc.max)
		}
		if rm > 2 {
			t.Errorf("range %d scale %.1f: along the aim %.1f px off", tc.rng, tc.scale, rm)
		}
	}
}

// Gliding back to the centre: the touch ends near the stick centre inside the
// return time, never past it.
func TestHzGlideToCentre(t *testing.T) {
	const cx, cy = int32(300), int32(800)
	var w wheel_walker
	w.spring.k, w.spring.c = wheel_spring_for(wheel_settle_ms)
	w.set_tau(wheel_rise_tau_ms)
	w.set_tail(wheel_tail_tau_ms, wheel_tail_mix)
	lx, ly := cx, cy
	var py int32
	for i := 0; i < 500; i++ { // sprint W held for 2 s
		lx, ly, _, py, _ = w.tick(lx, ly, cx, cy, cx, cy-282, true, 0.3)
	}
	w.spring.k, w.spring.c = wheel_spring_for(wheel_return_ms)
	var below15, past int
	for i := 0; i < 120; i++ { // 480 ms with no key
		lx, ly, _, py, _ = w.tick(lx, ly, cx, cy, cx, cy, true, 0.3)
		if below15 == 0 && float64(cy-py) < 0.15*282 {
			below15 = (i + 1) * 4
		}
		if py > cy+2 {
			past++
		}
	}
	t.Logf("back under 15%% tilt after %d ms, final offset %d px, ticks past the centre %d", below15, cy-py, past)
	if below15 == 0 || below15 > 260 {
		t.Errorf("under 15%% tilt after %d ms", below15)
	}
	if past > 0 {
		t.Errorf("the glide crossed the centre")
	}
}

func TestHzWheelMotionConfig(t *testing.T) {
	p, _, err := hz_build_params("competitive", nil, map[string]any{"WHEEL_MOTION": map[string]any{
		"SETTLE_MS": 150.0, "RETURN_MS": 90.0, "RISE_TAU_MS": 120.0, "RELEASE": "glide", "RISE_TAIL_MS": 200.0, "RISE_TAIL_MIX": 0.3, "FRAME_HZ": 144.0, "LAND_DWELL_SCALE": 2.0, "RELEASE_FALL": false,
		"RELEASE_GRACE_MS": map[string]any{"min": 60.0, "mean": 120.0, "max": 300.0, "sd": 40.0},
	}})
	if err != nil || p.WheelSettleMs != 150 || p.WheelReturnMs != 90 || p.WheelRiseTauMs != 120 || !p.ReleaseGlide || p.WheelTailMs != 200 || p.WheelTailMix != 0.3 || p.WheelFrameHz != 144 || p.WheelLandDwell != 2 || p.ReleaseFall || p.GraceMin != 60 || p.GraceMean != 120 || p.GraceMax != 300 || p.GraceSd != 40 {
		t.Fatalf("config not applied: %v %+v", err, p)
	}
	if p, _, err = hz_build_params("competitive", nil, map[string]any{"WHEEL_MOTION": map[string]any{
		"RELEASE_GRACE_MS": map[string]any{"min": 0.0, "mean": 0.0, "max": 0.0, "sd": 0.0},
	}}); err != nil || p.GraceMax != 0 {
		t.Errorf("grace off block: %v", err)
	}
	for _, bad := range []map[string]any{
		{"SETTLE_MS": 5.0},
		{"RISE_TAU_MS": 5.0},
		{"RISE_TAU_MS": 5000.0},
		{"RISE_TAIL_MIX": 1.5},
		{"RISE_TAIL_MIX": 0.5, "RISE_TAIL_MS": 5.0},
		{"FRAME_HZ": 10.0},
		{"LAND_DWELL_SCALE": -1.0},
		{"LAND_DWELL_SCALE": 9.0},
		{"FRAME_HZ": 5000.0},
		{"RETURN_MS": 5000.0},
		{"RELEASE_GRACE_MS": map[string]any{"min": 300.0, "mean": 200.0, "max": 100.0, "sd": 10.0}},
		{"RELEASE_GRACE_MS": map[string]any{"min": 50.0, "mean": 100.0, "max": 200.0, "sd": 0.0}},
	} {
		if _, _, err := hz_build_params("competitive", nil, map[string]any{"WHEEL_MOTION": bad}); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestHzForensicLog(t *testing.T) {
	dir := t.TempDir()
	var l hz_forensic_log
	path, err := l.start(dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != dir {
		t.Errorf("file %s not in %s", path, dir)
	}
	if p2, _ := l.start(dir, 1); p2 != path {
		t.Errorf("second start opened %s", p2)
	}
	l.note("wheel_down", 3, 100, 200, "anchor=1:-2")
	l.note("wheel_move", 3, 101, 199, "t=300:200 r=300:200 sh=0")
	l.note("up", 3, 0, 0, "")
	l.mu.Lock()
	l.w.Flush()
	l.mu.Unlock()
	raw, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[0], "# forensic v1") || lines[1] != "t,ev,id,x,y,info" {
		t.Fatalf("unexpected file:\n%s", raw)
	}
	f := strings.Split(lines[2], ",")
	if len(f) != 6 || f[1] != "wheel_down" || f[2] != "3" || f[5] != "anchor=1:-2" {
		t.Errorf("row %q", lines[2])
	}
	if now := hz_mono(); now < 1 || math.Abs(now-func() float64 { var x float64; fmt.Sscan(f[0], &x); return x }()) > 5 {
		t.Errorf("timestamp %q is not CLOCK_MONOTONIC seconds (now %.3f)", f[0], now)
	}
	// size cap: stops writing and says so
	l.max = 100
	for i := 0; i < 20; i++ {
		l.note("wheel_move", 3, 1, 1, "t=1:1 r=1:1 sh=0")
	}
	l.mu.Lock()
	l.w.Flush()
	l.mu.Unlock()
	raw, _ = os.ReadFile(path)
	if !strings.Contains(string(raw), "size cap reached") || l.enabled() {
		t.Errorf("cap not applied")
	}
}

// HZ_CAPTURE_OUT=path go test -run TestHzDumpWheelCapture writes a stick session
// in the format tools/capture_touch_forensic.sh produces (header, then one
// getevent -lt block per phase) so tools/analyze_touch_forensic.py can be run on
// what the loop would emit. Display 2560x1600, rotation 1, the example layout.
func TestHzDumpWheelCapture(t *testing.T) {
	out := os.Getenv("HZ_CAPTURE_OUT")
	if out == "" {
		t.Skip("HZ_CAPTURE_OUT not set")
	}
	var sw, sh = 2560.0, 1600.0
	cx, cy := int32(0.17395833333333333*sw), int32(0.7361111111111112*sh)
	rngWalk, rngRun := int32(0.05*sw), int32(0.11*sw)
	const xr, yr = 16001.0, 25601.0
	raw := func(x, y int32) (int64, int64) { // rotation 1: x_px = Y*ys, y_px = (xr-1-X)*xs
		return int64(math.Round(xr - 1 - float64(y)/(sh/xr))), int64(math.Round(float64(x) / (sw / yr)))
	}
	m := test_wheel_motion()
	r := hz_new_rng(21)

	type key struct {
		ms     int
		dx, dy int // net direction, y down is +1
	}
	phases := []struct {
		name  string
		total int
		keys  []key
		rng   int32
	}{}
	build := func(name string, total int, rng int32, gen func(add func(ms, dx, dy int))) {
		var ks []key
		gen(func(ms, dx, dy int) { ks = append(ks, key{ms, dx, dy}) })
		phases = append(phases, struct {
			name  string
			total int
			keys  []key
			rng   int32
		}{name, total, ks, rng})
	}
	build("strafe", 20000, rngWalk, func(add func(ms, dx, dy int)) {
		ms, dir := 500, -1
		for ms < 19000 {
			add(ms, dir, 0)
			hold := int(r.uni(150, 450))
			ms += hold
			gap := 40
			if r.f64() < 0.15 {
				gap = int(r.uni(500, 900)) // a real stop
			}
			add(ms, 0, 0)
			ms += gap
			dir = -dir
		}
		add(ms, 0, 0)
	})
	build("free", 25000, rngWalk, func(add func(ms, dx, dy int)) {
		ms := 500
		dirs := [][2]int{{0, -1}, {1, -1}, {1, 0}, {1, 1}, {0, 1}, {-1, 1}, {-1, 0}, {-1, -1}}
		for ms < 24000 {
			d := dirs[int(r.f64()*8)%8]
			add(ms, d[0], d[1])
			ms += int(r.uni(500, 2000))
			add(ms, 0, 0)
			ms += int(r.uni(60, 800))
		}
	})
	build("sprint", 25000, rngRun, func(add func(ms, dx, dy int)) {
		for ms := 500; ms < 23000; ms += 5000 {
			add(ms, 0, -1)
			add(ms+4000, 0, 0)
		}
	})
	build("press", 5000, rngWalk, func(add func(ms, dx, dy int)) {})

	var b strings.Builder
	fmt.Fprintf(&b, "### HEADER\ntool=sim\nmode=sim\nname=NVTCapacitiveTouchScreen\nx_max=16000\ny_max=25600\ndisplay=2560x1600\nrotation=1\n")
	fmt.Fprintf(&b, "cfg_wheel=\"WHEEL\":{\"POS\":[0.17395833333333333,0.7361111111111112],\"RANGE\":0.05,\"SHIFT_RANGE\":0.11,\"SHIFT_RANGE_ENABLE\":true}\n")
	fmt.Fprintf(&b, "cfg_screen=\"SCREEN\":{\"SIZE\":[2560,1600]}\n")
	var tid int64 = 100
	for pi, ph := range phases {
		fmt.Fprintf(&b, "### PHASE %s\n", ph.name)
		base := 1000.0 + float64(pi)*100
		line := func(ms int, typ, code string, val int64) {
			fmt.Fprintf(&b, "[%15.6f] %-12s %-20s %08x\n", base+float64(ms)/1000, typ, code, uint32(val))
		}
		var g wheel_grace
		var w wheel_walker
		w.set_tau(m.tau)
		w.set_tail(m.tau2, m.mix)
		hold_x, hold_y := cx, cy
		t0 := time.Unix(1000, 0)
		down := false
		lx, ly := cx, cy
		var sx, sy int32
		var dxn, dyn int
		ki := 0
		for ms := 0; ms < ph.total; ms += 4 {
			for ki < len(ph.keys) && ph.keys[ki].ms <= ms {
				dxn, dyn = ph.keys[ki].dx, ph.keys[ki].dy
				ki++
			}
			zero := dxn == 0 && dyn == 0
			res := g.step(t0.Add(time.Duration(ms)*time.Millisecond), zero, down, m.grace_on(), m)
			norm := 1.0
			if dxn != 0 && dyn != 0 {
				norm = 0.7071
			}
			tx, ty := cx+int32(math.Round(float64(dxn)*float64(ph.rng)*norm)), cy+int32(math.Round(float64(dyn)*float64(ph.rng)*norm))
			switch res.state {
			case gate_lift:
				if down {
					line(ms, "EV_ABS", "ABS_MT_TOUCH_MAJOR", 0)
					line(ms, "EV_ABS", "ABS_MT_TRACKING_ID", -1)
					line(ms, "EV_KEY", "BTN_TOUCH", 0)
					line(ms, "EV_SYN", "SYN_REPORT", 0)
					down = false
					w.reset()
					lx, ly = cx, cy
				}
			default:
				if res.state == gate_hold {
					w.spring.k, w.spring.c = m.k, m.c
					hold_x, hold_y = tx, ty
				} else if m.glide {
					w.spring.k, w.spring.c = m.rk, m.rc
					tx, ty = cx, cy
				} else {
					w.spring.k, w.spring.c = m.k, m.c
					tx, ty = hold_x, hold_y
				}
				if !down {
					tid++
					rx, ry := raw(cx, cy)
					line(ms, "EV_ABS", "ABS_MT_TRACKING_ID", tid)
					line(ms, "EV_ABS", "ABS_MT_POSITION_X", rx)
					line(ms, "EV_ABS", "ABS_MT_POSITION_Y", ry)
					line(ms, "EV_ABS", "ABS_MT_TOUCH_MAJOR", 9)
					line(ms, "EV_KEY", "BTN_TOUCH", 1)
					line(ms, "EV_SYN", "SYN_REPORT", 0)
					down = true
					sx, sy = cx, cy
				}
				var px, py int32
				var send bool
				lx, ly, px, py, send = w.tick(lx, ly, cx, cy, tx, ty, true, 0.3)
				if send && (px != sx || py != sy) {
					rx, ry := raw(px, py)
					line(ms, "EV_ABS", "ABS_MT_POSITION_X", rx)
					line(ms, "EV_ABS", "ABS_MT_POSITION_Y", ry)
					line(ms, "EV_SYN", "SYN_REPORT", 0)
					sx, sy = px, py
				}
			}
		}
	}
	if err := os.WriteFile(out, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The measured rise of a real thumb pushing the stick to the sprint ring (median of 8
// pushes, share of the hold radius after the first 3 px of motion), from
// tools/analyze_touch_forensic.py on a getevent capture of the user's thumb.
var real_rise = map[int]float64{20: 0.21, 40: 0.42, 60: 0.55, 80: 0.64, 100: 0.73, 150: 0.83, 200: 0.89, 300: 0.96, 400: 0.98, 600: 1.0}

func TestHzRiseMatchesRealThumb(t *testing.T) {
	const cx, cy, rng = int32(300), int32(800), int32(307)
	k, c := wheel_spring_for(wheel_settle_ms)
	got := map[int][]float64{}
	for trial := 0; trial < 40; trial++ {
		var w wheel_walker
		w.spring.k, w.spring.c = k, c
		w.set_tau(wheel_rise_tau_ms)
		w.set_tail(wheel_tail_tau_ms, wheel_tail_mix)
		lx, ly := cx, cy
		var series []float64
		for i := 0; i < 200; i++ {
			var py int32
			lx, ly, _, py, _ = w.tick(lx, ly, cx, cy, cx, cy-rng, true, 0.3)
			series = append(series, float64(cy-py)/float64(rng))
		}
		i0 := -1
		for i, v := range series {
			if v*float64(rng) > 3 {
				i0 = i
				break
			}
		}
		if i0 < 0 {
			t.Fatal("never moved")
		}
		for ms := range real_rise {
			j := i0 + ms/4
			if j < len(series) {
				got[ms] = append(got[ms], series[j])
			}
		}
	}
	worst := 0.0
	for _, ms := range []int{20, 40, 60, 80, 100, 150, 200, 300, 400, 600} {
		g := hz_pct(got[ms], 0.5)
		d := math.Abs(g - real_rise[ms])
		worst = math.Max(worst, d)
		t.Logf("%3d ms  mapper %.2f  real %.2f", ms, g, real_rise[ms])
		if d > 0.07 {
			t.Errorf("%d ms: mapper %.2f, real %.2f", ms, g, real_rise[ms])
		}
	}
	t.Logf("worst gap %.3f", worst)
}

func TestHzFrameClockGrid(t *testing.T) {
	var c hz_frame_clock
	t0 := time.Unix(1000, 0)
	c.start(t0, 120)
	var gaps []float64
	prev := t0
	for i := 0; i < 600; i++ {
		n := c.next()
		gaps = append(gaps, float64(n.Sub(prev))/1e6)
		prev = n
		c.advance(n)
	}
	mean := 0.0
	for _, g := range gaps {
		mean += g / float64(len(gaps))
		if g < 8.33-0.26 || g > 8.33+0.26 {
			t.Fatalf("gap %.3f ms outside the real 8.33 +- 0.25", g)
		}
	}
	if math.Abs(mean-1000.0/120) > 0.005 {
		t.Errorf("mean gap %.4f ms, want 8.3333 (the grid must not drift)", mean)
	}
	if p10, p90 := hz_pct(gaps, 0.1), hz_pct(gaps, 0.9); p90-p10 > 0.35 {
		t.Errorf("gap spread p10 %.3f p90 %.3f, real was 8.26..8.41", p10, p90)
	}
	// a stall of 50 ms restarts the grid instead of sending a burst
	now := c.next().Add(50 * time.Millisecond)
	c.advance(now)
	if d := c.next().Sub(now); d < 7*time.Millisecond || d > 10*time.Millisecond {
		t.Errorf("after a stall the next frame is %v away", d)
	}
}

// The stick rise through the whole walker with the slow tail, against the real curve, at
// the ramp scale of the game (0.3 spring noise like the live config).
func TestHzRiseTailBeatsSingleLag(t *testing.T) {
	worst := func(tau, tau2, mix float64) float64 {
		const cx, cy, rng = int32(300), int32(800), int32(307)
		k, c := wheel_spring_for(wheel_settle_ms)
		var w wheel_walker
		w.spring.k, w.spring.c = k, c
		w.set_tau(tau)
		w.set_tail(tau2, mix)
		lx, ly := cx, cy
		var series []float64
		for i := 0; i < 200; i++ {
			var py int32
			lx, ly, _, py, _ = w.tick(lx, ly, cx, cy, cx, cy-rng, true, 0)
			series = append(series, float64(cy-py)/float64(rng))
		}
		i0 := 0
		for i, v := range series {
			if v*float64(rng) > 3 {
				i0 = i
				break
			}
		}
		m := 0.0
		for ms, rv := range real_rise {
			if j := i0 + ms/4; j < len(series) {
				m = math.Max(m, math.Abs(series[j]-rv))
			}
		}
		return m
	}
	single, two := worst(72, 0, 0), worst(wheel_rise_tau_ms, wheel_tail_tau_ms, wheel_tail_mix)
	t.Logf("worst gap to the real rise: single lag %.3f, lag + tail %.3f", single, two)
	if two >= single || two > 0.03 {
		t.Errorf("lag + tail %.3f is not better than the single lag %.3f", two, single)
	}
}

func TestHzLandDwellMatchesReal(t *testing.T) {
	p, _, err := hz_build_params("competitive", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := hz_new_wheel_motion(p)
	var d []float64
	for i := 0; i < 4000; i++ {
		d = append(d, float64(m.sample_dwell())/1e6)
	}
	p50, p25, p90 := hz_pct(d, 0.5), hz_pct(d, 0.25), hz_pct(d, 0.9)
	t.Logf("landing dwell p25 %.0f p50 %.0f p90 %.0f ms (real 58 / 83 / 84-92)", p25, p50, p90)
	if p50 < 78 || p50 > 88 || p25 < 55 || p25 > 70 || p90 > 100 {
		t.Errorf("dwell quantiles off: %v %v %v", p25, p50, p90)
	}
	for _, v := range d {
		if v < 16 || v > 234 {
			t.Fatalf("dwell %v outside the measured range", v)
		}
	}
	m.dwell = 0
	if m.sample_dwell() != 0 {
		t.Error("dwell scale 0 must turn the dwell off")
	}
	m.dwell = 2
	if v := float64(m.sample_dwell()) / 1e6; v < 30 {
		t.Errorf("scale 2 gave %v ms", v)
	}
}

func TestHzReleaseFallShape(t *testing.T) {
	p, _, err := hz_build_params("competitive", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := hz_new_slot_attrs(7, p)
	var sum [hz_down_frames]float64
	n := 0
	for i := 0; i < 200; i++ {
		lvl := a.value(0, true)
		if lvl < 4 {
			continue
		}
		for k := 0; k < hz_down_frames; k++ {
			v := a.fall(0, k)
			if v < 1 || float64(v) > float64(lvl)*1.3+1 {
				t.Fatalf("fall frame %d = %d for level %d", k, v, lvl)
			}
			sum[k] += float64(v) / float64(lvl)
		}
		n++
	}
	var sh [hz_down_frames]float64
	for k := range sum {
		sh[k] = sum[k] / float64(n)
	}
	t.Logf("fall shares of the level: %.2f %.2f %.2f %.2f (real frames before a lift: 12.1 11.5 10.5 8.4 4.8)", sh[0], sh[1], sh[2], sh[3])
	if !(sh[0] > sh[1] && sh[1] > sh[2]) || sh[2] > 0.6 || sh[0] < 0.75 {
		t.Errorf("fall does not fall like the real thumb: %v", sh)
	}
	if a.fall(99, 0) != 1 || a.fall(0, 9) != 1 {
		t.Error("bad ids must give the floor value")
	}
}
