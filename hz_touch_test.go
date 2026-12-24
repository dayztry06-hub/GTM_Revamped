package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Bench checks for the touch signature: the TOUCH_MAJOR frame model, binary
// pressure, tap length, config and profile loading, the wheel walker. None of
// this needs a device. What a real panel and Android do with the events is not
// covered here.

// real_profile_json is tools/extract_touch_profile_slots.py run on
// real_touches.log (NVT panel, 144.9 s, 217 contacts, slot aware).
const real_profile_json = `{"meta":{"schema":"slots-1","total_contacts":217,"source":"/mnt/user-data/uploads/555e11d4-real_touches.log"},"taps_under_150ms":{"count":139,"touch_major_level":{"min":3.5,"max":16.25,"mean":9.507,"sd":2.451,"p5":5.3,"p25":7.536,"p50":9.8,"p75":11.367,"p95":12.9},"duration_ms":{"min":64.595,"max":141.798,"mean":87.469,"sd":15.639,"p5":66.055,"p25":74.547,"p50":83.355,"p75":94.859,"p95":116.109}},"short_holds_150_500ms":{"count":20,"touch_major_level":{"min":2.762,"max":11.913,"mean":8.809,"sd":2.561,"p5":3.131,"p25":8.461,"p50":9.422,"p75":10.382,"p95":11.299},"duration_ms":{"min":157.997,"max":499.272,"mean":268.624,"sd":103.917,"p5":166.299,"p25":188.694,"p50":229.439,"p75":314.409,"p95":475.153}},"long_holds_over_500ms":{"count":37,"touch_major_level":{"min":4.455,"max":20.458,"mean":10.271,"sd":2.957,"p5":6.57,"p25":8.685,"p50":10.153,"p75":11.111,"p95":16.345},"duration_ms":{"min":507.861,"max":19022.364,"mean":3901.9,"sd":3808.79,"p5":595.015,"p25":991.142,"p50":3366.527,"p75":5049.67,"p95":11147.684}},"tap_duration_ms":{"min":64.595,"max":141.798,"mean":87.469,"sd":15.639,"p5":66.055,"p25":74.547,"p50":83.355,"p75":94.859,"p95":116.109},"inter_touch_gap_ms":{"min":8.149,"max":4353.87,"mean":313.406,"sd":594.095,"p5":14.546,"p25":67.042,"p50":100.952,"p75":317.837,"p95":1078.326}}`

// example_humanize_block is the HUMANIZE block of configs/EXAMPLE.JSON
// without the keys that are not about the signature.
const example_humanize_block = `{
 "ENABLED": true, "PROFILE": "competitive",
 "TOUCH_SIGNATURE": {"PRESSURE_RAW": 1, "TOUCH_MAJOR_FRAME_MS": 8.333, "TOUCH_MAJOR_REVERT": 0.2, "TOUCH_MAJOR_WANDER_SD": 1.2,
  "TOUCH_MAJOR_LEVEL": {"CLICK": {"min": 3.5, "max": 16.5, "mean": 9.5, "sd": 2.5}, "PRESS": {"min": 2.8, "max": 12.5, "mean": 8.8, "sd": 2.6},
                        "WHEEL": {"min": 4.5, "max": 20.5, "mean": 10.3, "sd": 2.9}, "DRAG": {"min": 4.5, "max": 20.5, "mean": 10.3, "sd": 2.9}}},
 "TAP_DURATION_MS": {"min": 50, "mean": 85, "max": 150, "sigma": 15},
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
	for i := 0; i < 100000; i++ {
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

func mean(xs []float64) float64 {
	var s float64
	for _, v := range xs {
		s += v
	}
	return s / float64(len(xs))
}

// one contact of class cls, returns every TOUCH_MAJOR the driver would report
// (the release frame excluded) and the samples.
func hz_contact(r *hz_rng, p *hz_params, cls hz_class, fixed, hold float64) ([]int32, []hz_sample) {
	pl := hz_sample_plan(r, p, cls, 1, fixed)
	g := hz_new_touch_gen(r.fork(), p, pl, cls, true)
	ss := hz_run_to_end(g, hold)
	var m []int32
	for _, s := range ss {
		if s.kind != TouchActionRelease {
			m = append(m, s.major)
		}
	}
	return m, ss
}

// The frame model against real_touches.log: every frame carries a value, no
// value repeats, holds move by +-1 in 80..95% of frames, the rise takes two
// frames and the fall four.
func TestHzFrameModelStepsAndNeverRepeats(t *testing.T) {
	prof := hz_real_profile(t)
	p, used, err := hz_build_params("competitive", prof, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("profile used: %v", used)
	r := hz_new_rng(1)
	var steps []int
	var up, down int
	for i := 0; i < 4000; i++ {
		m, _ := hz_contact(r, &p, p.Click, 0, 0)
		for j := 1; j < len(m); j++ {
			if m[j] == m[j-1] {
				t.Fatalf("contact %d repeats %d at frame %d", i, m[j], j)
			}
			if j >= 2 && j < len(m)-hz_down_frames {
				d := int(m[j] - m[j-1])
				steps = append(steps, d)
				if d > 0 {
					up++
				} else {
					down++
				}
			}
		}
	}
	one, two, big := 0, 0, 0
	for _, d := range steps {
		switch a := int(math.Abs(float64(d))); {
		case a == 1:
			one++
		case a == 2:
			two++
		default:
			big++
		}
	}
	n := float64(len(steps))
	t.Logf("hold steps: |1| %.3f |2| %.3f |3+| %.3f, up %.3f", float64(one)/n, float64(two)/n, float64(big)/n, float64(up)/float64(up+down))
	// real taps: |1| .85, |2| .12, |3| .016; long holds |1| .91
	if f := float64(one) / n; f < 0.80 || f > 0.95 {
		t.Errorf("share of +-1 steps %.3f outside 0.80..0.95", f)
	}
	if f := float64(big) / n; f > 0.05 {
		t.Errorf("share of 3+ steps %.3f", f)
	}
}

func TestHzFrameModelLevelsPerClass(t *testing.T) {
	prof := hz_real_profile(t)
	p, _, _ := hz_build_params("competitive", prof, nil)
	r := hz_new_rng(2)
	type cs struct {
		name        string
		cls         hz_class
		fixed, hold float64
		want, wsd   float64
		tol, sdlo   float64
		n           int
	}
	for _, c := range []cs{
		{"tap", p.Click, 0, 0, 9.5, 2.5, 0.5, 0.7, 3000},
		{"press", p.Press, -1, 300, 8.8, 2.6, 0.9, 0.7, 3000},
		{"hold", p.Wheel, -1, 3000, 10.3, 2.9, 0.5, 0.7, 600},
	} {
		var lv, dev, peaks []float64
		for i := 0; i < c.n; i++ {
			m, _ := hz_contact(r, &p, c.cls, c.fixed, c.hold)
			if len(m) < hz_down_frames+3 {
				t.Fatalf("%s: contact of %d frames", c.name, len(m))
			}
			hold := m[2 : len(m)-hz_down_frames]
			var s float64
			pk := 0.0
			for _, v := range hold {
				s += float64(v)
				pk = math.Max(pk, float64(v))
			}
			mu := s / float64(len(hold))
			lv = append(lv, mu)
			peaks = append(peaks, pk)
			for _, v := range hold {
				dev = append(dev, float64(v)-mu)
			}
		}
		t.Logf("%s: level mean %.2f sd %.2f (real %.1f %.1f), within contact sd %.2f, peak p5 %.0f p50 %.0f p95 %.0f max %.0f",
			c.name, mean(lv), math.Sqrt(hz_var(lv)), c.want, c.wsd, math.Sqrt(hz_var(dev)),
			hz_pct(peaks, 0.05), hz_pct(peaks, 0.5), hz_pct(peaks, 0.95), hz_pct(peaks, 1))
		if math.Abs(mean(lv)-c.want) > c.tol {
			t.Errorf("%s level mean %.2f want %.1f", c.name, mean(lv), c.want)
		}
		if sd := math.Sqrt(hz_var(lv)); sd < c.wsd*c.sdlo || sd > c.wsd*1.15 {
			t.Errorf("%s level sd %.2f want ~%.1f", c.name, sd, c.wsd)
		}
		if math.Sqrt(hz_var(dev)) < 0.7 || math.Sqrt(hz_var(dev)) > 2.2 {
			t.Errorf("%s within-contact sd %.2f outside 0.7..2.2 (real 1.0 taps, 1.8 long holds)", c.name, math.Sqrt(hz_var(dev)))
		}
		if hz_pct(peaks, 1) > 30 {
			t.Errorf("%s peak max %v", c.name, hz_pct(peaks, 1))
		}
	}
}

func TestHzFrameModelRampsAndEnd(t *testing.T) {
	prof := hz_real_profile(t)
	p, _, _ := hz_build_params("competitive", prof, nil)
	r := hz_new_rng(3)
	var r0, r1, f0, f1, f2 []float64
	for i := 0; i < 4000; i++ {
		m, ss := hz_contact(r, &p, p.Click, 0, 0)
		if ss[len(ss)-1].kind != TouchActionRelease || ss[len(ss)-1].major != 0 {
			t.Fatalf("last sample is not a release with major 0: %+v", ss[len(ss)-1])
		}
		if ss[0].kind != TouchActionRequire || ss[0].at != 0 {
			t.Fatalf("first sample %+v", ss[0])
		}
		lv := mean32(m[2 : len(m)-hz_down_frames])
		if lv < 6 {
			continue // ratios of tiny levels are rounding noise
		}
		r0, r1 = append(r0, float64(m[0])/lv), append(r1, float64(m[1])/lv)
		n := len(m)
		f0, f1, f2 = append(f0, float64(m[n-4])/lv), append(f1, float64(m[n-3])/lv), append(f2, float64(m[n-2])/lv)
	}
	t.Logf("rise shares %.2f %.2f (real .64 .9); fall shares %.2f %.2f %.2f (real .85 .62 .36)", mean(r0), mean(r1), mean(f0), mean(f1), mean(f2))
	if math.Abs(mean(r0)-0.64) > 0.12 || math.Abs(mean(r1)-0.9) > 0.12 {
		t.Errorf("rise shares %.2f %.2f", mean(r0), mean(r1))
	}
	if mean(f0) < 0.7 || mean(f0) > 1.0 || mean(f1) < 0.5 || mean(f1) > 0.8 || mean(f2) < 0.25 || mean(f2) > 0.5 {
		t.Errorf("fall shares %.2f %.2f %.2f", mean(f0), mean(f1), mean(f2))
	}
}

func mean32(xs []int32) float64 {
	var s float64
	for _, v := range xs {
		s += float64(v)
	}
	return s / float64(len(xs))
}

// Frames land on the panel grid: 8.33 ms with the small jitter of the log.
func TestHzFrameGridAndTapDuration(t *testing.T) {
	prof := hz_real_profile(t)
	p, _, _ := hz_build_params("competitive", prof, nil)
	r := hz_new_rng(4)
	var durs, per []float64
	for i := 0; i < 5000; i++ {
		_, ss := hz_contact(r, &p, p.Click, 0, 0)
		last := ss[len(ss)-1]
		durs = append(durs, last.at)
		if math.Abs(math.Mod(last.at, p.TickMs)) > 1e-6 && math.Abs(math.Mod(last.at, p.TickMs)-p.TickMs) > 1e-6 {
			t.Fatalf("release at %v is not a whole number of %.3f ms frames", last.at, p.TickMs)
		}
		for j := 1; j < len(ss)-1; j++ {
			per = append(per, ss[j].at-ss[j-1].at)
		}
	}
	t.Logf("tap duration p5 %.1f p25 %.1f p50 %.1f p75 %.1f p95 %.1f (real 66 74.5 83.4 94.9 116)", hz_pct(durs, 0.05), hz_pct(durs, 0.25), hz_pct(durs, 0.5), hz_pct(durs, 0.75), hz_pct(durs, 0.95))
	t.Logf("frame period p5 %.2f p50 %.2f p95 %.2f (real 8.0 8.33 8.58)", hz_pct(per, 0.05), hz_pct(per, 0.5), hz_pct(per, 0.95))
	if m := hz_pct(durs, 0.5); m < 78 || m > 92 {
		t.Errorf("median tap %.1f", m)
	}
	if hz_pct(per, 0.05) < 7.4 || hz_pct(per, 0.95) > 9.3 {
		t.Errorf("frame period outside 7.4..9.3 ms")
	}
}

// Real taps (748 touches of the in game and circle captures): 82% never change position by a raw unit, the
// rest shift a few px in the last frames while the finger lifts (median 3 px), the first 50 ms of a contact never move.
func TestHzTapsMoveLikeRealTaps(t *testing.T) {
	prof := hz_real_profile(t)
	p, _, _ := hz_build_params("competitive", prof, nil)
	r := hz_new_rng(5)
	const n = 6000
	moved := 0
	var mags []float64
	for i := 0; i < n; i++ {
		pl := hz_sample_plan(r, &p, p.Click, 1, 0)
		g := hz_new_touch_gen(r.fork(), &p, pl, p.Click, true)
		ss := hz_run_to_end(g, 0)
		var mx float64
		for _, s := range ss {
			d := math.Hypot(s.dx, s.dy)
			mx = math.Max(mx, d)
		}
		if mx > 0.05 {
			moved++
			mags = append(mags, mx)
		}
	}
	share := float64(moved) / n
	t.Logf("taps that move: %.1f%% (real 15..18), median shift %.2f px (real 3.0), p90 %.2f", 100*share, hz_pct(mags, 0.5), hz_pct(mags, 0.9))
	if share < 0.08 || share > 0.32 {
		t.Errorf("%.1f%% of taps move, real 15..18%%", 100*share)
	}
	if m := hz_pct(mags, 0.5); m < 1.2 || m > 6 {
		t.Errorf("median tap shift %.2f px", m)
	}
	if hz_pct(mags, 0.99) > 40 {
		t.Errorf("p99 tap shift %.1f px", hz_pct(mags, 0.99))
	}
	// holds do wander, within the micro bound
	_, ss := hz_contact(r, &p, p.Click, -1, 3000)
	var mx float64
	for _, s := range ss {
		mx = math.Max(mx, math.Hypot(s.dx, s.dy))
	}
	t.Logf("3 s hold of CLICK class: max displacement %.2f px (bound %.1f)", mx, p.Click.Micro.Bound)
	if mx > p.Click.Micro.Bound*1.6+0.5 {
		t.Errorf("hold displacement %v", mx)
	}
}

// Slow level wander of a long hold: one second means move by about 1.3 raw
// units in the real log (sd 1.26), not by 3.
func TestHzLongHoldWander(t *testing.T) {
	prof := hz_real_profile(t)
	p, _, _ := hz_build_params("competitive", prof, nil)
	r := hz_new_rng(6)
	var d []float64
	for i := 0; i < 300; i++ {
		m, _ := hz_contact(r, &p, p.Wheel, -1, 6000)
		fr := int(1000 / p.TickMs)
		for a := fr; a+fr < len(m)-8; a += fr {
			d = append(d, mean32(m[a+fr/2:a+fr])-mean32(m[a-fr/2:a]))
		}
	}
	t.Logf("one second change of the 0.5 s mean: sd %.2f raw", math.Sqrt(hz_var(d)))
	if sd := math.Sqrt(hz_var(d)); sd > 2.2 || sd < 0.3 {
		t.Errorf("wander sd %.2f", sd)
	}
}

func TestHzProfileLoadAndConfig(t *testing.T) {
	prof := hz_real_profile(t)
	p, used, err := hz_build_params("competitive", prof, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(used) < 4 {
		t.Errorf("profile used only %v", used)
	}
	if math.Abs(p.Click.Level.Mean-9.507) > 1e-3 || math.Abs(p.Wheel.Level.Mean-10.271) > 1e-3 || p.MajorAxisMax != 255 {
		t.Errorf("levels %v %v axis %v", p.Click.Level, p.Wheel.Level, p.MajorAxisMax)
	}
	// the old extractor's file has no slots-1 marker: ignored whole
	old := &hz_profile_file{}
	_ = json.Unmarshal([]byte(`{"meta":{"total_contacts":182},"taps_under_150ms":{"count":154,"touch_major_level":{"mean":10.6,"sd":2.6,"min":2,"max":22}}}`), old)
	q, used2, err := hz_build_params("competitive", old, nil)
	if err != nil || len(used2) != 0 || q.Click.Level.Mean != hz_profile("competitive").Click.Level.Mean {
		t.Errorf("unmarked profile applied: %v %v %v", used2, q.Click.Level, err)
	}
	var blk map[string]any
	if err := json.Unmarshal([]byte(example_humanize_block), &blk); err != nil {
		t.Fatal(err)
	}
	q, _, legacy, err := hz_build_params_ex("competitive", prof, blk)
	if err != nil || len(legacy) != 0 {
		t.Fatalf("example block: err %v legacy %v", err, legacy)
	}
	if q.Click.Level.Mean != 9.5 || q.TickMs != 8.333 || q.TapMean != 85 {
		t.Errorf("block not applied: %+v %v %v", q.Click.Level, q.TickMs, q.TapMean)
	}
	// legacy keys are reported and do nothing
	var blk2 map[string]any
	_ = json.Unmarshal([]byte(`{"TOUCH_SIGNATURE":{"TOUCH_MAJOR_RAMP_UP_MS":50,"TOUCH_MAJOR_HOLD_STEP_MS":24,"TOUCH_MAJOR_PEAK":{"CLICK":{"min":9,"max":15,"mean":11}}}}`), &blk2)
	q, _, legacy, err = hz_build_params_ex("competitive", nil, blk2)
	if err != nil || len(legacy) != 3 || q.Click.Level.Mean != hz_profile("competitive").Click.Level.Mean {
		t.Errorf("legacy keys: %v %v level %v", legacy, err, q.Click.Level)
	}
	// bad values are rejected as a whole
	for name, js := range map[string]string{
		"level above axis": `{"TOUCH_SIGNATURE":{"TOUCH_MAJOR_LEVEL":{"CLICK":{"min":3,"max":300,"mean":9,"sd":2}}}}`,
		"zero sd":          `{"TOUCH_SIGNATURE":{"TOUCH_MAJOR_LEVEL":{"CLICK":{"min":3,"max":16,"mean":9,"sd":0}}}}`,
		"frame 1 ms":       `{"TOUCH_SIGNATURE":{"TOUCH_MAJOR_FRAME_MS":1}}`,
	} {
		var b map[string]any
		_ = json.Unmarshal([]byte(js), &b)
		if _, _, _, err := hz_build_params_ex("competitive", nil, b); err == nil {
			t.Errorf("%s accepted", name)
		}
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
	if m := hz_pct(ivs, 0.5); math.Abs(m-prof.Gap["p50"])/prof.Gap["p50"] > 0.1 {
		t.Errorf("p50 %v want ~%v", m, prof.Gap["p50"])
	}
	if q := hz_pct(ivs, 0.95); math.Abs(q-prof.Gap["p95"])/prof.Gap["p95"] > 0.12 {
		t.Errorf("p95 %v want ~%v", q, prof.Gap["p95"])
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
// thumb holds up to 0.06 on the real panel; the log's largest raw value is 29.
func TestHzNormalizedSize(t *testing.T) {
	prof := hz_real_profile(t)
	p, _, _ := hz_build_params("competitive", prof, nil)
	if p.MajorAxisMax != 255 {
		t.Fatalf("axis max %v", p.MajorAxisMax)
	}
	r := hz_new_rng(31)
	var tap, hold []float64
	for i := 0; i < 4000; i++ {
		m, _ := hz_contact(r, &p, p.Click, 0, 0)
		for _, v := range m {
			tap = append(tap, float64(v)/p.MajorAxisMax)
		}
	}
	for i := 0; i < 300; i++ {
		m, _ := hz_contact(r, &p, p.Wheel, -1, 5000)
		for _, v := range m {
			hold = append(hold, float64(v)/p.MajorAxisMax)
		}
	}
	t.Logf("tap size p50 %.3f p99 %.3f max %.3f; hold size p50 %.3f p99 %.3f max %.3f",
		hz_pct(tap, 0.5), hz_pct(tap, 0.99), hz_pct(tap, 1), hz_pct(hold, 0.5), hz_pct(hold, 0.99), hz_pct(hold, 1))
	if hz_pct(tap, 1) > 0.09 || hz_pct(hold, 1) > 0.115 {
		t.Errorf("sizes above what the real finger reaches (raw 17 taps, 29 holds)")
	}
}

// ---- wheel walker ----

// hold_w runs the real wheel path (wheel_walker.tick every 4 ms) with W held for
// secs seconds on virtual time. The stick centre is (cx, cy), W is range px up.
func hold_w(secs float64, scale float64, old_gating bool) (ts, ys []float64) {
	const cx, cy, rng = int32(300), int32(800), int32(180)
	var w wheel_walker
	if !old_gating { // commit 5 had the stock underdamped pair
		w.spring.k, w.spring.c = wheel_spring_for(wheel_settle_ms)
		w.set_tau(wheel_rise_tau_ms)
		w.set_tail(wheel_tail_tau_ms, wheel_tail_mix)
	}
	lx, ly := cx+3, cy-4 // wheel_pos_last after a release: init + rand_offset
	tx, ty := cx, cy-rng
	have := false
	py := ly
	for i := 0; float64(i)*4 < secs*1000; i++ {
		if !old_gating {
			var send bool
			var qy int32
			lx, ly, _, qy, send = w.tick(lx, ly, cx, cy, tx, ty, true, scale)
			if send {
				py = qy
			}
		} else {
			// the loop of commit 5: shape every tick, but the ramp, drift and spring
			// only while the ramp position differs from the shaped target
			sx, sy := w.shape.apply(cx, cy, tx, ty, scale)
			if lx != sx || ly != sy {
				lx, ly = update_wheel_xy(lx, ly, sx, sy)
				dx, dy := w.drift.step(scale)
				_, py = w.spring.follow(lx+dx, ly+dy, scale)
			} else if !have {
				py = ly
			}
		}
		have = true
		ts = append(ts, float64(i)*4/1000)
		ys = append(ys, float64(cy-py)) // forward travel in px, positive = towards full tilt
	}
	return
}

// Holding W for 30 s: the touch must reach the held distance and never move
// back towards the stick centre afterwards.
func TestHzWheelWalkerHoldW(t *testing.T) {
	const rng = 180.0
	ts, ys := hold_w(30, 0.3, false)
	// reaching full tilt: the rise lag has an e-fold of about 80 ms
	reach := -1
	for i, y := range ys {
		if y >= rng-1.5 {
			reach = i
			break
		}
	}
	if reach < 0 {
		t.Fatalf("never reached %v px, max %v", rng, ys[len(ys)-1])
	}
	settle := reach + int(2000/4) // two seconds after first arrival
	lo, hi := math.Inf(1), math.Inf(-1)
	var late []float64
	for _, y := range ys[settle:] {
		lo, hi = math.Min(lo, y), math.Max(hi, y)
		late = append(late, y)
	}
	t.Logf("reached %.1f px at %.2f s; after 2 s: min %.2f max %.2f mean %.3f sd %.3f px, last %.2f", rng, ts[reach], lo, hi, mean(late), math.Sqrt(hz_var(late)), ys[len(ys)-1])
	if lo < rng-3 {
		t.Errorf("backward excursion: %.2f px forward travel after settling, target %.0f", lo, rng)
	}
	// no excursion at any time after the first arrival that exceeds the settled band,
	// the overshoot of the spring is forward
	for i := reach; i < len(ys); i++ {
		if ys[i] < rng-3 {
			t.Fatalf("at %.2f s forward travel fell to %.2f px", ts[i], ys[i])
		}
		if ys[i] > rng+3 {
			t.Fatalf("at %.2f s forward travel overshot to %.2f px", ts[i], ys[i])
		}
	}
	// monotonic approach: forward travel never decreases by more than 3 px (a real thumb wobbles 1 to 2 px along the push) from its running maximum
	runmax := 0.0
	for i, y := range ys {
		runmax = math.Max(runmax, y)
		if runmax-y > 3 {
			t.Fatalf("at %.2f s travel %.2f is %.2f px behind its own maximum", ts[i], y, runmax-y)
		}
	}
	if sd := math.Sqrt(hz_var(late)); sd > 1.0 {
		t.Errorf("settled sd %.2f px", sd)
	}
	if out := os.Getenv("HZ_WALK_OUT"); out != "" {
		var b strings.Builder
		_, yo := hold_w(30, 0.3, true)
		for i := range ts {
			fmt.Fprintf(&b, "%.3f,%.2f,%.2f\n", ts[i], ys[i], yo[i])
		}
		if err := os.WriteFile(out, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// The regression: with the commit 5 gating (spring only while the ramp
// position differs from the shaped target) the touch crawls to full tilt, one
// spring tick per flip of the shaped target. The walker integrates every tick.
func TestHzWheelWalkerBeatsOldGating(t *testing.T) {
	arrive := func(old bool) []float64 {
		var out []float64
		for i := 0; i < 100; i++ {
			ts, ys := hold_w(6, 0.3, old)
			at := 6.0
			for j, y := range ys {
				if y >= 177.3 {
					at = ts[j]
					break
				}
			}
			out = append(out, at)
		}
		return out
	}
	o, n := arrive(true), arrive(false)
	t.Logf("time to 98.5%% of the held distance: commit 5 loop p50 %.2f p95 %.2f s, walker p50 %.2f p95 %.2f s", hz_pct(o, 0.5), hz_pct(o, 0.95), hz_pct(n, 0.5), hz_pct(n, 0.95))
	if hz_pct(o, 0.5) < 0.8 {
		t.Errorf("old loop no longer crawls (p50 %.2f s): the regression test lost its meaning", hz_pct(o, 0.5))
	}
	if hz_pct(n, 1) > 0.5 {
		t.Errorf("walker slower than 0.5 s: %.2f", hz_pct(n, 1))
	}
}

// Transitions: W held, then W+D, then D only, then released. The walker keeps
// following the target and sends only on output change.
func TestHzWheelWalkerTransitions(t *testing.T) {
	var w wheel_walker
	w.spring.k, w.spring.c = wheel_spring_for(wheel_settle_ms)
	w.set_tau(wheel_rise_tau_ms)
	w.set_tail(wheel_tail_tau_ms, wheel_tail_mix)
	const cx, cy, rng = int32(300), int32(800), int32(180)
	lx, ly := cx, cy
	sent := 0
	type seg struct {
		tx, ty int32
		ms     int
	}
	for _, s := range []seg{{cx, cy - rng, 1500}, {cx + rng*707/1000, cy - rng*707/1000, 1500}, {cx + rng, cy, 1500}} {
		var px, py int32
		for i := 0; i < s.ms/4; i++ {
			var send bool
			lx, ly, px, py, send = w.tick(lx, ly, cx, cy, s.tx, s.ty, true, 0.3)
			if send {
				sent++
			}
		}
		if math.Hypot(float64(px-s.tx), float64(py-s.ty)) > 4.5 { // thumb_shape moves the aim sideways by up to shape_lat_limit*scale px
			t.Errorf("segment to %d,%d ended at %d,%d", s.tx, s.ty, px, py)
		}
	}
	w.reset()
	if w.have {
		t.Error("reset kept state")
	}
	t.Logf("%d position events in 4.5 s (%d ticks)", sent, 4500/4)
	if sent > 4500/4 {
		t.Errorf("more events than ticks")
	}
}

// HZ_GETEVENT_OUT=path go test -run TestHzDumpGetevent writes about a minute
// of simulated emission in `getevent -lt` format (what the virtual device
// would report, unchanged duplicates removed like the kernel does), for
// extract_touch_profile.py and tools/extract_touch_profile_slots.py.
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
	h := hz_new_engine(5, p, nil, nil)
	r := hz_new_rng(9)
	var b strings.Builder
	clock := 1000.0
	line := func(ts float64, typ, code string, val int64) {
		fmt.Fprintf(&b, "[%15.6f] %-12s %-20s %08x\n", ts, typ, code, uint32(val))
	}
	var tid int64
	limit := 60.0
	if v := os.Getenv("HZ_DUMP_SECONDS"); v != "" {
		fmt.Sscan(v, &limit)
	}
	for clock < 1000+limit {
		var cls hz_class
		var fixed, hold float64
		switch u := r.f64(); {
		case u < 0.80:
			cls, fixed = p.Click, 0
		case u < 0.88:
			cls, fixed, hold = p.Press, -1, r.uni(180, 480)
		default:
			cls, fixed, hold = p.Wheel, -1, r.uni(600, 5000)
		}
		pl := hz_sample_plan(r, &p, cls, 1, fixed)
		g := hz_new_touch_gen(r.fork(), &p, pl, cls, true)
		ss := hz_run_to_end(g, hold)
		lx, ly, lm := int64(-1), int64(-1), int64(-1)
		for j, s := range ss {
			ts := clock + s.at/1000
			x, y := 500+int64(math.Round(s.dx)), 700+int64(math.Round(s.dy))
			switch {
			case j == 0:
				tid++
				line(ts, "EV_ABS", "ABS_MT_TRACKING_ID", tid)
				line(ts, "EV_ABS", "ABS_MT_POSITION_X", x)
				line(ts, "EV_ABS", "ABS_MT_POSITION_Y", y)
				line(ts, "EV_ABS", "ABS_MT_TOUCH_MAJOR", int64(s.major))
				line(ts, "EV_ABS", "ABS_MT_PRESSURE", 1)
				line(ts, "EV_KEY", "BTN_TOUCH", 1)
				lx, ly, lm = x, y, int64(s.major)
			case s.kind == TouchActionRelease:
				line(ts, "EV_ABS", "ABS_MT_TOUCH_MAJOR", 0)
				line(ts, "EV_ABS", "ABS_MT_PRESSURE", 0)
				line(ts, "EV_ABS", "ABS_MT_TRACKING_ID", -1)
				line(ts, "EV_KEY", "BTN_TOUCH", 0)
			default:
				if x != lx {
					line(ts, "EV_ABS", "ABS_MT_POSITION_X", x)
					lx = x
				}
				if y != ly {
					line(ts, "EV_ABS", "ABS_MT_POSITION_Y", y)
					ly = y
				}
				if int64(s.major) != lm {
					line(ts, "EV_ABS", "ABS_MT_TOUCH_MAJOR", int64(s.major))
					lm = int64(s.major)
				}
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
	_ = regexp.MustCompile
}

func TestHzMajorStats(t *testing.T) {
	var h hz_major_stats
	for _, v := range []int32{6, 12, 9} {
		func() {
			h.mu.Lock()
			e := &h.s[3]
			if e.n == 0 || v < e.min {
				e.min = v
			}
			if e.n == 0 || v > e.max {
				e.max = v
			}
			e.last = v
			e.n++
			h.mu.Unlock()
		}()
	}
	l := h.drain(255)
	if len(l) != 1 || !strings.Contains(l[0], "slot=3 n=3 raw last=9 min=6 max=12") || !strings.Contains(l[0], "size last=0.035 max=0.047") {
		t.Fatalf("%q", l)
	}
	if len(h.drain(255)) != 0 {
		t.Fatal("counters not reset")
	}
	hz_note_major(99, 5) // out of range slot is ignored
}
