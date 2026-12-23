package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Bench checks for the touch signature: TOUCH_MAJOR ramp, binary pressure,
// tap length, config and profile loading, wheel chain amplitudes. None of this
// needs a device. What a real panel and Android do with the events is not
// covered here.

// real_profile_json holds the numbers of the Lenovo Y700 Gen 3 capture
// (touch_profile.json, 182 contacts) in the shape extract_touch_profile.py writes.
const real_profile_json = `{
 "meta": {"total_contacts": 182, "touch_major_raw_max_observed": 28},
 "taps_under_150ms": {"count": 154,
  "duration_ms": {"min": 0.0, "p25": 66.1, "p50": 82.5, "p75": 91.6, "p95": 115.4, "max": 149.9, "mean": 76.9},
  "touch_major_peak": {"min": 2, "p25": 9, "p50": 11, "p75": 13, "p95": 15, "max": 22, "mean": 10.62},
  "touch_major_mean_within_hold": {"min": 1.5, "p50": 8.11, "p95": 11, "max": 13.5},
  "touch_major_stdev_within_hold": {"min": 0.0, "p50": 2.65, "p95": 4.4, "max": 9.85}},
 "short_holds_150_500ms": {"count": 15,
  "duration_ms": {"min": 158.0, "p25": 181.8, "p50": 250.0, "p75": 300.1, "p95": 473.9, "max": 473.9, "mean": 262.2},
  "touch_major_peak": {"min": 7, "p25": 12, "p50": 13, "p75": 13, "p95": 15, "max": 15, "mean": 12.4}},
 "long_holds_over_500ms": {"count": 13,
  "duration_ms": {"min": 507.9, "p25": 991.1, "p50": 3366.5, "p75": 4367.0, "p95": 11174.2, "max": 11174.2, "mean": 3988.1},
  "touch_major_peak": {"min": 12, "p25": 14, "p50": 15, "p75": 18, "p95": 28, "max": 28, "mean": 16.92}},
 "inter_touch_gap_ms": {"min": 8.1, "p25": 76.0, "p50": 183.3, "p75": 401.3, "p95": 1651.1, "max": 4908.8, "mean": 426.7}
}`

// example_humanize_block is the HUMANIZE block of configs/EXAMPLE.JSON
// without the keys that are not about the signature.
const example_humanize_block = `{
 "ENABLED": true, "PROFILE": "competitive",
 "TOUCH_SIGNATURE": {"PRESSURE_RAW": 1, "TOUCH_MAJOR_RAMP_UP_MS": 50, "TOUCH_MAJOR_RAMP_DOWN_MS": 40, "TOUCH_MAJOR_FRAME_MS": 8,
  "TOUCH_MAJOR_PEAK": {"CLICK": {"min": 9, "max": 15, "mean": 11}, "PRESS": {"min": 12, "max": 15, "mean": 13},
                       "WHEEL": {"min": 14, "max": 18, "mean": 15}, "DRAG": {"min": 14, "max": 18, "mean": 15}},
  "TOUCH_MAJOR_HOLD_STDEV": 2.5, "TOUCH_MAJOR_HOLD_STEP_MS": 24},
 "TAP_DURATION_MS": {"min": 50, "mean": 82, "max": 150, "sigma": 15},
 "INTER_TAP_GAP_MS": {"min": 50, "p50": 183, "p95": 1651},
 "WHEEL": true, "DRIFT_SCALE": {"CLICK": 1.0, "PRESS": 1.0, "WHEEL": 0.3, "DRAG": 1.0}
}`

func hz_real_profile(t testing.TB) *hz_profile_file {
	f := &hz_profile_file{}
	if err := json.Unmarshal([]byte(real_profile_json), f); err != nil {
		t.Fatal(err)
	}
	return f
}

func hz_run_to_end(g *hz_touch_gen, release_after float64) []hz_sample {
	var out []hz_sample
	released := false
	for i := 0; i < 20000; i++ {
		s, done := g.next()
		if done {
			break
		}
		out = append(out, s)
		if !released && release_after > 0 && s.at >= release_after {
			g.request_release(s.at)
			released = true
		}
	}
	return out
}

func TestHzTapDurationNormal(t *testing.T) {
	p := hz_profile("competitive")
	r := hz_new_rng(1)
	const n = 100000
	xs := make([]float64, n)
	var sum float64
	for i := range xs {
		xs[i] = hz_sample_plan(r, &p, p.Click, 1, 0).contact
		sum += xs[i]
		if xs[i] < 50 || xs[i] > 150 {
			t.Fatalf("tap %v outside 50..150", xs[i])
		}
	}
	mean := sum / n
	lo, hi := hz_phi((p.TapMin-p.TapMean)/p.TapSd), hz_phi((p.TapMax-p.TapMean)/p.TapSd)
	cdf := func(x float64) float64 { return (hz_phi((x-p.TapMean)/p.TapSd) - lo) / (hi - lo) }
	if d := hz_ks(append([]float64(nil), xs...), cdf); d > hz_ks_crit(n) {
		t.Errorf("KS vs truncated normal(82,15): D=%.5f crit=%.5f", d, hz_ks_crit(n))
	}
	t.Logf("tap duration mean %.1f ms p5 %.1f p50 %.1f p95 %.1f", mean, hz_pct(xs, 0.05), hz_pct(xs, 0.5), hz_pct(xs, 0.95))
	if mean < 70 || mean > 95 {
		t.Errorf("tap mean %v outside 70..95", mean)
	}
}

func TestHzTouchMajorPeaksAndShape(t *testing.T) {
	p := hz_profile("competitive")
	r := hz_new_rng(2)
	type kase struct {
		name    string
		cls     hz_class
		release float64 // 0 = fixed tap length
	}
	for _, c := range []kase{{"CLICK", p.Click, 0}, {"PRESS", p.Press, 300}, {"WHEEL", p.Wheel, 1500}, {"DRAG", p.Drag, 800}} {
		lo, hi := c.cls.Peak.Min, c.cls.Peak.Max
		var peaks []float64
		for i := 0; i < 4000; i++ {
			fixed := 0.0
			if c.release > 0 {
				fixed = -1
			}
			pl := hz_sample_plan(r, &p, c.cls, 1, fixed)
			g := hz_new_touch_gen(r.fork(), &p, pl, c.cls, true)
			ss := hz_run_to_end(g, c.release*r.uni(0.7, 1.3))
			last := ss[len(ss)-1]
			if last.kind != TouchActionRelease {
				t.Fatalf("%s: stream does not end in a release", c.name)
			}
			moves := ss[:len(ss)-1]
			if f := moves[0]; f.kind != TouchActionRequire || f.major < 2 || f.major > 3 {
				t.Fatalf("%s: first sample %+v, want a require with TOUCH_MAJOR 2..3", c.name, f)
			}
			if fin := moves[len(moves)-1]; fin.major != 1 {
				t.Fatalf("%s: final TOUCH_MAJOR before release is %d, want 1", c.name, fin.major)
			}
			mx := int32(0)
			for _, s := range moves {
				if s.major > mx {
					mx = s.major
				}
				if s.major < 1 || float64(s.major) > p.MajorAxisMax {
					t.Fatalf("%s: major %d outside 1..%v", c.name, s.major, p.MajorAxisMax)
				}
			}
			if float64(mx) != pl.peak {
				t.Fatalf("%s: observed peak %d != sampled peak %v", c.name, mx, pl.peak)
			}
			if pl.peak < lo || pl.peak > hi {
				t.Fatalf("%s: peak %v outside %v..%v", c.name, pl.peak, lo, hi)
			}
			peaks = append(peaks, float64(mx))

			// ramp up: starts low, never falls, climbs in steps, not a jump
			top := 0
			for top < len(moves) && moves[top].at < pl.ramp_up-1e-9 {
				top++
			}
			if top < 3 {
				t.Fatalf("%s: only %d samples in the ramp up (%v ms)", c.name, top, pl.ramp_up)
			}
			for j := 1; j <= top && j < len(moves); j++ {
				d := moves[j].major - moves[j-1].major
				if d < 0 {
					t.Fatalf("%s: ramp up falls at %d: %v", c.name, j, moves[:j+1])
				}
				if d > 4 {
					t.Fatalf("%s: ramp up jumps %d units in one frame", c.name, d)
				}
			}
			// hold: never above the peak, never more than 3 below it
			for _, s := range moves {
				if s.at >= pl.ramp_up && s.at <= g.release_at+1e-9 && (float64(s.major) > pl.peak || float64(s.major) < pl.peak-3) {
					t.Fatalf("%s: hold value %d with peak %v at %.1f ms", c.name, s.major, pl.peak, s.at)
				}
			}
			// ramp down: never rises
			prev := int32(99)
			for _, s := range moves {
				if s.at > g.release_at {
					if s.major > prev {
						t.Fatalf("%s: ramp down rises %d -> %d", c.name, prev, s.major)
					}
					prev = s.major
				}
			}
			if pl.contact > 0 && math.Abs(last.at-pl.contact) > 1e-6 {
				t.Fatalf("%s: contact %v want %v", c.name, last.at, pl.contact)
			}
		}
		t.Logf("%s peak window %v..%v mean %v: observed mean %.2f p5 %.0f p95 %.0f", c.name, lo, hi, c.cls.Peak.Mean, mean(peaks), hz_pct(peaks, 0.05), hz_pct(peaks, 0.95))
		if m := mean(peaks); math.Abs(m-c.cls.Peak.Mean) > 0.6 {
			t.Errorf("%s: mean peak %.2f vs configured mean %v", c.name, m, c.cls.Peak.Mean)
		}
	}
}

func mean(xs []float64) float64 {
	var s float64
	for _, v := range xs {
		s += v
	}
	return s / float64(len(xs))
}

// A single simulated tap next to the profile's statistics for real taps. The
// profile holds percentiles only, there is no raw real timeline in it.
func TestHzSimulatedTapTimeline(t *testing.T) {
	prof := hz_real_profile(t)
	p := hz_profile("competitive")
	r := hz_new_rng(77)
	var pl hz_touch_plan
	var ss []hz_sample
	for { // a tap near the real median length
		pl = hz_sample_plan(r, &p, p.Click, 1, 0)
		if math.Abs(pl.contact-prof.Taps.Duration["p50"]) < 2 {
			ss = hz_run_to_end(hz_new_touch_gen(r.fork(), &p, pl, p.Click, true), 0)
			break
		}
	}
	var b strings.Builder
	for _, s := range ss {
		if s.kind == TouchActionRelease {
			fmt.Fprintf(&b, "\n  %6.1f ms  release", s.at)
		} else {
			fmt.Fprintf(&b, "\n  %6.1f ms  TOUCH_MAJOR %2d", s.at, s.major)
		}
	}
	t.Logf("simulated tap, %.1f ms, peak %v:%s", pl.contact, pl.peak, b.String())
	t.Logf("real taps (154): duration p25/p50/p75 = %v/%v/%v ms, TOUCH_MAJOR peak p25/p50/p75 = %v/%v/%v, stdev within hold p50 %v",
		prof.Taps.Duration["p25"], prof.Taps.Duration["p50"], prof.Taps.Duration["p75"],
		prof.Taps.MajorPeak["p25"], prof.Taps.MajorPeak["p50"], prof.Taps.MajorPeak["p75"], 2.65)

	// the simulated population against the same percentiles
	var durs, peaks []float64
	for i := 0; i < 20000; i++ {
		pl := hz_sample_plan(r, &p, p.Click, 1, 0)
		durs = append(durs, pl.contact)
		peaks = append(peaks, pl.peak)
	}
	for _, q := range []struct {
		name      string
		got, want float64
		tol       float64
	}{
		{"duration p50", hz_pct(durs, 0.5), prof.Taps.Duration["p50"], 5},
		{"duration p95", hz_pct(durs, 0.95), prof.Taps.Duration["p95"], 14},
		{"peak p50", hz_pct(peaks, 0.5), prof.Taps.MajorPeak["p50"], 1},
		{"peak p75", hz_pct(peaks, 0.75), prof.Taps.MajorPeak["p75"], 1.5},
	} {
		t.Logf("%s: simulated %.1f real %.1f", q.name, q.got, q.want)
		if math.Abs(q.got-q.want) > q.tol {
			t.Errorf("%s: simulated %.1f vs real %.1f (tol %v)", q.name, q.got, q.want, q.tol)
		}
	}
}

func TestHzProfileLoadAndConfig(t *testing.T) {
	prof := hz_real_profile(t)
	// defaults already equal what the real profile gives for the peak windows
	p, used, err := hz_build_params("competitive", prof, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("from touch_profile.json: %v", used)
	want := map[string]hz_range{"CLICK": {9, 15, 11}, "PRESS": {12, 15, 13}, "WHEEL": {14, 18, 15}, "DRAG": {14, 18, 15}}
	got := map[string]hz_range{"CLICK": p.Click.Peak, "PRESS": p.Press.Peak, "WHEEL": p.Wheel.Peak, "DRAG": p.Drag.Peak}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s peak window %+v want %+v", k, got[k], w)
		}
	}
	if !p.GapEnabled || p.GapP50 != 183.3 || p.GapP95 != 1651.1 {
		t.Errorf("gap %+v", p)
	}
	if p.TapMean != 82.5 || p.TapSd < 18 || p.TapSd > 20 {
		t.Errorf("tap from profile: mean %v sd %v", p.TapMean, p.TapSd)
	}
	// the EXAMPLE.JSON block wins over the profile file
	var blk map[string]any
	if err := json.Unmarshal([]byte(example_humanize_block), &blk); err != nil {
		t.Fatal(err)
	}
	p, _, err = hz_build_params("competitive", prof, blk)
	if err != nil {
		t.Fatal(err)
	}
	if p.TapMean != 82 || p.TapSd != 15 || p.GapP50 != 183 || p.GapP95 != 1651 || p.MajorRampUpMs != 50 || p.MajorRampDownMs != 40 || p.MajorHoldSd != 2.5 || p.MajorHoldStepMs != 24 || p.TickMs != 8 {
		t.Errorf("block not applied: %+v", p)
	}
	// no profile file: built in defaults equal the block
	d, _, err := hz_build_params("competitive", nil, blk)
	if err != nil || d.Click.Peak != p.Click.Peak || d.TapMean != 82 {
		t.Errorf("defaults differ from block: %v %+v", err, d.Click.Peak)
	}
	// bad values are rejected as a whole and the previous set stays
	for _, bad := range []string{
		`{"TOUCH_SIGNATURE":{"TOUCH_MAJOR_PEAK":{"CLICK":{"min":9,"max":300,"mean":11}}}}`,
		`{"TOUCH_SIGNATURE":{"TOUCH_MAJOR_PEAK":{"CLICK":{"min":9,"max":15,"mean":20}}}}`,
		`{"TAP_DURATION_MS":{"min":50,"mean":82,"max":150,"sigma":0}}`,
		`{"INTER_TAP_GAP_MS":{"min":50,"p50":900,"p95":100}}`,
		`{"TOUCH_SIGNATURE":{"TOUCH_MAJOR_RAMP_UP_MS":0}}`,
	} {
		var bm map[string]any
		_ = json.Unmarshal([]byte(bad), &bm)
		q, _, err := hz_build_params("competitive", nil, bm)
		if err == nil {
			t.Errorf("accepted %s", bad)
		}
		if q.Click.Peak != hz_profile("competitive").Click.Peak {
			t.Errorf("bad block leaked into the result: %s", bad)
		}
	}
	// a profile with too few contacts leaves the defaults alone
	thin := &hz_profile_file{}
	_ = json.Unmarshal([]byte(`{"short_holds_150_500ms":{"touch_major_peak":{"p25":13,"p50":13,"p75":13,"p95":13}}}`), thin)
	if q, _, _ := hz_build_params("competitive", thin, nil); q.Press.Peak != (hz_range{12, 15, 13}) {
		t.Errorf("degenerate window accepted: %+v", q.Press.Peak)
	}
}

func TestHzAutoFireGap(t *testing.T) {
	prof := hz_real_profile(t)
	p, _, _ := hz_build_params("competitive", prof, nil)
	h := hz_new_engine(3, p, nil, nil)
	var ivs []float64
	for i := 0; i < 50000; i++ {
		_, iv := h.auto_fire_times(30, 40)
		ivs = append(ivs, iv)
	}
	t.Logf("auto fire gap min %.0f p50 %.0f p95 %.0f ms", hz_pct(ivs, 0), hz_pct(ivs, 0.5), hz_pct(ivs, 0.95))
	if hz_pct(ivs, 0) < 40 {
		t.Errorf("gap below the configured interval")
	}
	if m := hz_pct(ivs, 0.5); math.Abs(m-183.3)/183.3 > 0.1 {
		t.Errorf("p50 %v want ~183", m)
	}
	if q := hz_pct(ivs, 0.95); math.Abs(q-1651.1)/1651.1 > 0.12 {
		t.Errorf("p95 %v want ~1651", q)
	}
	// a configured interval slower than the distribution is kept
	_, iv := h.auto_fire_times(30, 5000)
	if iv < 4000 {
		t.Errorf("configured 5000 ms interval became %v", iv)
	}
	// without the block the old 12% jitter stays
	q := hz_profile("competitive")
	h2 := hz_new_engine(3, q, nil, nil)
	for i := 0; i < 1000; i++ {
		_, iv := h2.auto_fire_times(30, 100)
		if iv < 50 || iv > 200 {
			t.Fatalf("no gap block: interval %v strayed from 100", iv)
		}
	}
}

func TestHzSlotAttrsRamp(t *testing.T) {
	p := hz_profile("competitive")
	a := hz_new_slot_attrs(1, p)
	first := map[int32]bool{}
	for i := 0; i < 200; i++ {
		v := a.value(int32(i%10), true)
		if v < 2 || v > 3 {
			t.Fatalf("legacy touch starts at %d, want 2..3", v)
		}
		first[v] = true
	}
	// after the ramp the value stays inside the WHEEL window and never above its peak
	for id := int32(0); id < 10; id++ {
		a.value(id, true)
	}
	for k := 0; k < 200; k++ {
		v := a.value(3, false)
		if v < 1 || float64(v) > p.Wheel.Peak.Max {
			t.Fatalf("legacy touch value %d", v)
		}
	}
}

func TestHzUinputDeclarations(t *testing.T) {
	src, err := os.ReadFile("u_input_interface.go")
	if err != nil {
		src, err = os.ReadFile("u_input_interface.go.src")
	}
	if err != nil {
		t.Skip("u_input_interface.go not next to the test")
	}
	s := string(src)
	for _, re := range []string{`absMax\[absMtTouchMajor\]\s*=\s*255\b`, `absMax\[absMtPressure\]\s*=\s*1\b`} {
		if !regexp.MustCompile(re).MatchString(s) {
			t.Errorf("missing declaration %s", re)
		}
	}
	// move templates carry no pressure event: while held it is not re-emitted
	for _, name := range []string{"move", "switch_move"} {
		m := regexp.MustCompile(name + ` := getEventsMMap\(\[\]evdev\.Event\{(?s:(.*?))\}\)`).FindStringSubmatch(s)
		if m == nil {
			t.Fatalf("template %s not found", name)
		}
		if strings.Contains(m[1], "ABS_MT_PRESSURE") {
			t.Errorf("template %s still carries pressure", name)
		}
	}
	// touch down templates carry the fixed 1, releases the 0, and nothing else
	for _, m := range regexp.MustCompile(`Code: ABS_MT_PRESSURE, Value: (\S+?)\}`).FindAllStringSubmatch(s, -1) {
		if m[1] != "0" && m[1] != "1" {
			t.Errorf("pressure value %q is not 0 or 1", m[1])
		}
	}
}

// ---- wheel chain: the stock thumb_shape -> thumb_drift -> thumb_spring chain at the retuned amplitudes ----

func TestHzWheelChainAmplitudes(t *testing.T) {
	const ticks = 5000 / 4 // 5 s at the 4 ms loop tick
	const runs = 2000
	const R = 300 // px from the stick centre to the held target
	// held W: target is straight ahead. dev = distance of the sent point from the target.
	var angs, drifts, short, devs, lat []float64
	var maxA, maxD, maxDev float64
	for i := 0; i < runs; i++ {
		var sh thumb_shape
		var dr thumb_drift
		var sp thumb_spring
		for k := 0; k < ticks; k++ {
			shx, shy := sh.apply(1000, 1000, 1000, 1000-R) // shape output
			dx, dy := dr.step(1)
			px, py := sp.follow(shx+dx, shy+dy, 1)
			if k > 200 { // the first 0.8 s are the spring settling onto the target
				angs = append(angs, sh.a)
				drifts = append(drifts, dr.x)
				short = append(short, sh.s)
				// radial miss (along the held direction) is what decides sprint
				rad := float64(1000-R) - float64(py)
				devs = append(devs, rad)
				lat = append(lat, float64(px-1000))
				maxDev = math.Max(maxDev, math.Abs(rad))
			}
			maxA, maxD = math.Max(maxA, math.Abs(sh.a)), math.Max(maxD, math.Abs(dr.x))
		}
	}
	sd := func(x []float64) float64 { return math.Sqrt(hz_var(x)) }
	t.Logf("angle sd %.2f deg max %.2f deg (lateral %.1f px sd at R=%d); drift sd %.2f px max %.2f px; radial shortfall mean %.2f px; radial miss from target sd %.2f px p99 %.2f px max %.2f px",
		sd(angs)*180/math.Pi, maxA*180/math.Pi, sd(lat), R, sd(drifts), maxD, mean(short), sd(devs), hz_pct(devs, 0.99), maxDev)
	if maxA > 0.0314+1e-9 || sd(angs) > 0.02 || sd(angs) < 0.005 {
		t.Errorf("angle wander sd %v max %v rad", sd(angs), maxA)
	}
	if maxD > 1.0+1e-9 || sd(drifts) > 0.5 || sd(drifts) < 0.2 {
		t.Errorf("drift sd %v max %v px", sd(drifts), maxD)
	}
	// the held position must stay on the target side: never short of it by more than a pixel or two
	if m := mean(devs); math.Abs(m) > 0.3 {
		t.Errorf("held position is centred %v px off the full target", m)
	}
	if maxDev > 2 || hz_pct(devs, 0.99) > 1 || hz_pct(devs, 0.01) < -1 {
		t.Errorf("radial miss p1 %v p99 %v max %v px", hz_pct(devs, 0.01), hz_pct(devs, 0.99), maxDev)
	}
	if sd(devs) > 1.0 {
		t.Errorf("radial wander sd %v px", sd(devs))
	}
	// scale 0 freezes drift
	var dr thumb_drift
	for k := 0; k < 1000; k++ {
		if x, y := dr.step(0); x != 0 || y != 0 {
			t.Fatal("DRIFT_SCALE.WHEEL 0 must freeze the drift")
		}
	}
}

func TestHzAnchorOffsets(t *testing.T) {
	var xs, ys []float64
	seen := map[[2]int32]int{}
	for i := 0; i < 100000; i++ {
		x, y := anchor_offset()
		if math.Hypot(float64(x), float64(y)) > 15 {
			t.Fatalf("offset %d,%d beyond 15 px", x, y)
		}
		xs, ys = append(xs, float64(x)), append(ys, float64(y))
		seen[[2]int32{x, y}]++
	}
	t.Logf("anchor offset sd x %.2f y %.2f px, %d distinct points", math.Sqrt(hz_var(xs)), math.Sqrt(hz_var(ys)), len(seen))
	if sd := math.Sqrt(hz_var(xs)); sd < 5 || sd > 7 {
		t.Errorf("sd x %v", sd)
	}
	// 100 simulated binds of one key: spread and no exact repeats of the previous anchor to speak of
	var bx []float64
	rep := 0
	var px, py int32 = 1 << 20, 1 << 20
	for i := 0; i < 100; i++ {
		x, y := anchor_offset()
		bx = append(bx, float64(x))
		if x == px && y == py {
			rep++
		}
		px, py = x, y
	}
	t.Logf("100 binds: sd x %.2f px, immediate exact repeats %d", math.Sqrt(hz_var(bx)), rep)
	if math.Sqrt(hz_var(bx)) < 4.5 || rep > 3 {
		t.Errorf("100 binds spread sd %v repeats %d", math.Sqrt(hz_var(bx)), rep)
	}
}

// Android reports size as raw / axis max. Index taps read 0.01..0.04 and
// thumb holds up to 0.06 on the real panel.
func TestHzNormalizedSize(t *testing.T) {
	p := hz_profile("competitive")
	if p.MajorAxisMax != 255 {
		t.Fatalf("axis max %v", p.MajorAxisMax)
	}
	r := hz_new_rng(31)
	var tapPeaks, holdPeaks []float64
	for i := 0; i < 5000; i++ {
		tapPeaks = append(tapPeaks, hz_sample_plan(r, &p, p.Click, 1, 0).peak/p.MajorAxisMax)
		holdPeaks = append(holdPeaks, hz_sample_plan(r, &p, p.Wheel, 1, -1).peak/p.MajorAxisMax)
	}
	t.Logf("tap size p5 %.3f p50 %.3f p95 %.3f max %.3f; hold size p50 %.3f max %.3f",
		hz_pct(tapPeaks, 0.05), hz_pct(tapPeaks, 0.5), hz_pct(tapPeaks, 0.95), hz_pct(tapPeaks, 1), hz_pct(holdPeaks, 0.5), hz_pct(holdPeaks, 1))
	if hz_pct(tapPeaks, 0) < 0.01 || hz_pct(tapPeaks, 1) > 0.06 || hz_pct(tapPeaks, 0.5) < 0.03 || hz_pct(tapPeaks, 0.5) > 0.05 {
		t.Errorf("tap sizes outside 0.01..0.06")
	}
	if hz_pct(holdPeaks, 1) > 0.075 {
		t.Errorf("hold size %v", hz_pct(holdPeaks, 1))
	}
}

// ---- simulated getevent log, for extract_touch_profile.py ----

// HZ_GETEVENT_OUT=/path go test -run TestHzDumpGetevent writes a getevent -lt
// style log of simulated contacts (taps, short and long holds) so the real
// extractor can be run on them.
func TestHzDumpGetevent(t *testing.T) {
	out := os.Getenv("HZ_GETEVENT_OUT")
	if out == "" {
		t.Skip("HZ_GETEVENT_OUT not set")
	}
	prof := hz_real_profile(t)
	p, _, err := hz_build_params("competitive", prof, nil)
	if err != nil {
		t.Fatal(err)
	}
	for env, dst := range map[string]*float64{"HZ_RAMP_UP_MS": &p.MajorRampUpMs, "HZ_RAMP_DOWN_MS": &p.MajorRampDownMs} {
		if v, err := strconv.ParseFloat(os.Getenv(env), 64); err == nil { // what-if runs for tuning
			*dst = v
		}
	}
	h := hz_new_engine(5, p, nil, nil)
	r := hz_new_rng(9)
	var b strings.Builder
	clock := 1000.0
	line := func(ts float64, typ, code string, val int64) {
		fmt.Fprintf(&b, "[%15.6f] %-12s %-20s %08x\n", ts, typ, code, uint32(val))
	}
	var tid int64
	for i := 0; i < 3000; i++ {
		var cls hz_class
		var fixed, hold float64
		switch u := r.f64(); {
		case u < 0.85:
			cls, fixed = p.Click, 0
		case u < 0.93:
			cls, fixed, hold = p.Press, -1, r.uni(180, 480)
		default:
			cls, fixed, hold = p.Wheel, -1, r.uni(600, 5000)
		}
		pl := hz_sample_plan(r, &p, cls, 1, fixed)
		g := hz_new_touch_gen(r.fork(), &p, pl, cls, true)
		ss := hz_run_to_end(g, hold)
		for j, s := range ss {
			ts := clock + s.at/1000
			switch {
			case j == 0:
				tid++
				line(ts, "EV_ABS", "ABS_MT_TRACKING_ID", tid)
				line(ts, "EV_ABS", "ABS_MT_POSITION_X", 500+int64(s.dx))
				line(ts, "EV_ABS", "ABS_MT_POSITION_Y", 700+int64(s.dy))
				line(ts, "EV_ABS", "ABS_MT_TOUCH_MAJOR", int64(s.major))
				line(ts, "EV_ABS", "ABS_MT_PRESSURE", 1)
				line(ts, "EV_KEY", "BTN_TOUCH", 1)
			case s.kind == TouchActionRelease:
				line(ts, "EV_ABS", "ABS_MT_PRESSURE", 0)
				line(ts, "EV_ABS", "ABS_MT_TRACKING_ID", -1)
				line(ts, "EV_KEY", "BTN_TOUCH", 0)
			default:
				line(ts, "EV_ABS", "ABS_MT_POSITION_X", 500+int64(s.dx))
				line(ts, "EV_ABS", "ABS_MT_POSITION_Y", 700+int64(s.dy))
				line(ts, "EV_ABS", "ABS_MT_TOUCH_MAJOR", int64(s.major))
			}
			line(ts, "EV_SYN", "SYN_REPORT", 0)
		}
		_, gap := h.auto_fire_times(30, 40)
		clock += ss[len(ss)-1].at/1000 + gap/1000
	}
	if err := os.WriteFile(out, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %d lines to %s", strings.Count(b.String(), "\n"), out)
	_ = sort.Float64s
}
