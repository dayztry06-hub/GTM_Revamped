package main

import (
	"math"
	"sort"
	"sync"
	"testing"
	"time"
)

// Validation harness for the humanizer. Everything here runs without a device:
// samplers and state machines are driven with a virtual clock.

func hz_phi(z float64) float64 { return 0.5 * (1 + math.Erf(z/math.Sqrt2)) }

// ks returns the Kolmogorov-Smirnov statistic of xs against cdf.
func hz_ks(xs []float64, cdf func(float64) float64) float64 {
	sort.Float64s(xs)
	n := float64(len(xs))
	d := 0.0
	for i, x := range xs {
		f := cdf(x)
		d = math.Max(d, math.Max(math.Abs(f-float64(i)/n), math.Abs(float64(i+1)/n-f)))
	}
	return d
}

func hz_ks_crit(n int) float64 { return 1.95 / math.Sqrt(float64(n)) } // alpha = 0.001

func TestHzRNG(t *testing.T) {
	r := hz_new_rng(12345)
	const n = 400000
	var su, su2, sn, sn2 float64
	for i := 0; i < n; i++ {
		u := r.f64()
		su += u
		su2 += u * u
		z := r.norm()
		sn += z
		sn2 += z * z
	}
	if m := su / n; math.Abs(m-0.5) > 0.003 {
		t.Errorf("uniform mean %v", m)
	}
	if v := su2/n - 0.25; math.Abs(v-1.0/12) > 0.002 {
		t.Errorf("uniform var %v", v)
	}
	if m := sn / n; math.Abs(m) > 0.01 {
		t.Errorf("normal mean %v", m)
	}
	if v := sn2 / n; math.Abs(v-1) > 0.02 {
		t.Errorf("normal var %v", v)
	}
	a, b := hz_new_rng(7), hz_new_rng(7)
	for i := 0; i < 100; i++ {
		if a.u64() != b.u64() {
			t.Fatal("same seed must give same stream")
		}
	}
}

func TestHzTapDurationDistribution(t *testing.T) {
	p := hz_default_params()
	r := hz_new_rng(1)
	const n = 100000
	xs := make([]float64, n)
	for i := range xs {
		xs[i] = hz_sample_plan(r, &p, 1, 0).contact
	}
	lo, hi := hz_phi((math.Log(p.TapMinMs)-p.TapMu)/p.TapSigma), hz_phi((math.Log(p.TapMaxMs)-p.TapMu)/p.TapSigma)
	cdf := func(x float64) float64 {
		return (hz_phi((math.Log(x)-p.TapMu)/p.TapSigma) - lo) / (hi - lo)
	}
	atmin := 0
	for _, x := range xs {
		if x < p.TapMinMs || x > p.TapMaxMs {
			t.Fatalf("duration %v outside bounds", x)
		}
		if x == p.TapMinMs || x == p.TapMaxMs {
			atmin++
		}
	}
	if atmin > n/2000 {
		t.Errorf("point mass on the bounds: %d", atmin)
	}
	if d := hz_ks(append([]float64(nil), xs...), cdf); d > hz_ks_crit(n) {
		t.Errorf("KS vs truncated lognormal: D=%.5f crit=%.5f", d, hz_ks_crit(n))
	}
	sort.Float64s(xs)
	t.Logf("duration median=%.1f ms p5=%.1f p95=%.1f", xs[n/2], xs[n/20], xs[n*19/20])
	if med := xs[n/2]; math.Abs(med-math.Exp(p.TapMu)) > 1.5 {
		t.Errorf("median %v want ~%v", med, math.Exp(p.TapMu))
	}
	// fatigue scales the median
	r = hz_new_rng(2)
	ys := make([]float64, 20000)
	for i := range ys {
		ys[i] = hz_sample_plan(r, &p, 1.3, 0).contact
	}
	sort.Float64s(ys)
	if m := ys[len(ys)/2]; m < xs[n/2]*1.2 || m > xs[n/2]*1.35 {
		t.Errorf("fatigue 1.3 median %v vs base %v", m, xs[n/2])
	}
}

func TestHzMajorDistribution(t *testing.T) {
	p := hz_default_params()
	r := hz_new_rng(3)
	const n = 100000
	xs := make([]float64, n)
	for i := range xs {
		xs[i] = hz_sample_plan(r, &p, 1, 0).major0
	}
	lo, hi := hz_phi((p.MajorMin-p.MajorMu)/p.MajorSd), hz_phi((p.MajorMax-p.MajorMu)/p.MajorSd)
	cdf := func(x float64) float64 { return (hz_phi((x-p.MajorMu)/p.MajorSd) - lo) / (hi - lo) }
	if d := hz_ks(xs, cdf); d > hz_ks_crit(n) {
		t.Errorf("KS major: D=%.5f crit=%.5f", d, hz_ks_crit(n))
	}
	if xs[0] < p.MajorMin || xs[n-1] > p.MajorMax {
		t.Errorf("major bounds %v %v", xs[0], xs[n-1])
	}
}

func hz_run_gen(g *hz_touch_gen) []hz_sample {
	var out []hz_sample
	for i := 0; i < 5000; i++ {
		s, done := g.next()
		if done {
			break
		}
		out = append(out, s)
	}
	return out
}

func TestHzTapStream(t *testing.T) {
	p := hz_default_params()
	r := hz_new_rng(4)
	const n = 20000
	var rampMin, rampMax, decMin, decMax = 1e9, 0.0, 1e9, 0.0
	for i := 0; i < n; i++ {
		pl := hz_sample_plan(r, &p, 1, 0)
		g := hz_new_touch_gen(r.fork(), &p, pl, p.Click, true)
		ss := hz_run_gen(g)
		if len(ss) < 4 {
			t.Fatalf("stream too short: %d", len(ss))
		}
		first, last := ss[0], ss[len(ss)-1]
		if first.kind != TouchActionRequire || first.at != 0 || last.kind != TouchActionRelease {
			t.Fatalf("bad framing %+v ... %+v", first, last)
		}
		if math.Abs(last.at-pl.contact) > 1e-6 {
			t.Fatalf("contact %v want %v", last.at, pl.contact)
		}
		rampMin, rampMax = math.Min(rampMin, pl.ramp), math.Max(rampMax, pl.ramp)
		decMin, decMax = math.Min(decMin, pl.decay), math.Max(decMax, pl.decay)
		if pl.decay >= pl.ramp {
			t.Fatalf("decay %v not faster than ramp %v", pl.decay, pl.ramp)
		}
		maxp, prevAt := 0, -1.0
		for j, s := range ss {
			if s.kind == TouchActionRelease {
				continue
			}
			if s.pressure < 1 || s.pressure > 255 || s.major < 1 || s.major > 255 {
				t.Fatalf("range pressure=%d major=%d", s.pressure, s.major)
			}
			if int(s.pressure) > maxp {
				maxp = int(s.pressure)
			}
			if j > 0 && j < len(ss)-1 {
				if gap := s.at - prevAt; gap < p.TickMs*(1-p.TickJit)-1e-9 || gap > p.TickMs*(1+p.TickJit)+1e-9 {
					if j != len(ss)-2 { // the last grid step may be shortened onto the end
						t.Fatalf("sample gap %v", gap)
					}
				}
			}
			prevAt = s.at
			if math.Abs(s.dx) > p.Click.DriftBound+1e-9 || math.Abs(s.dy) > p.Click.DriftBound+1e-9 {
				t.Fatalf("drift %v %v", s.dx, s.dy)
			}
			if s.at > pl.ramp+60 && s.at <= g.release_at {
				bound := 3*p.Click.PressSd + pl.over*math.Exp(-(s.at-pl.ramp)/p.OverRelaxMs) + 1.5/pl.peak
				if dev := math.Abs(float64(s.pressure)/pl.peak - 1); dev > bound {
					t.Fatalf("hold jitter %v > %v", dev, bound)
				}
			}
		}
		if float64(maxp) < pl.peak*0.85 || float64(maxp) > pl.peak*(1+pl.over+3*p.Click.PressSd)+1.5 {
			t.Fatalf("max pressure %d vs peak %v", maxp, pl.peak)
		}
		// position is frozen once decay starts
		var fx, fy float64
		for _, s := range ss {
			if s.at <= g.release_at {
				fx, fy = s.dx, s.dy
			} else if s.dx != fx || s.dy != fy {
				t.Fatalf("position moved during decay")
			}
		}
		// decay segment must fall monotonically
		prev := 1e9
		for _, s := range ss {
			if s.at > g.release_at && s.kind == TouchActionMove {
				if float64(s.pressure) > prev+1 {
					t.Fatalf("decay not monotone")
				}
				prev = float64(s.pressure)
			}
		}
	}
	if rampMin < p.RampMin || rampMax > p.RampMax || decMin < p.DecayMin*0.2 || decMax > p.DecayMax {
		t.Errorf("ramp [%v,%v] decay [%v,%v]", rampMin, rampMax, decMin, decMax)
	}
	t.Logf("ramp %.1f..%.1f ms, decay %.1f..%.1f ms", rampMin, rampMax, decMin, decMax)
}

func TestHzSpeedProfile(t *testing.T) {
	for _, m := range []float64{0.45, 0.5, 0.55} {
		if hz_s_pos(0, m) != 0 || math.Abs(hz_s_pos(1, m)-1) > 1e-12 {
			t.Fatalf("endpoints m=%v", m)
		}
		best, bt, prev := 0.0, 0.0, 0.0
		for i := 0; i <= 10000; i++ {
			tau := float64(i) / 10000
			if s := hz_s_pos(tau, m); s < prev-1e-12 {
				t.Fatalf("not monotone")
			} else {
				prev = s
			}
			if v := hz_s_vel(tau, m); v > best {
				best, bt = v, tau
			}
		}
		if math.Abs(bt-m) > 1e-3 || math.Abs(best-math.Pi/2) > 1e-6 {
			t.Errorf("m=%v peak at %v value %v", m, bt, best)
		}
		if hz_s_vel(0, m) != 0 || math.Abs(hz_s_vel(1, m)) > 1e-12 {
			t.Errorf("speed must be zero at both ends")
		}
		// numeric derivative agrees with the closed form
		for _, tau := range []float64{0.1, 0.3, 0.7, 0.9} {
			d := (hz_s_pos(tau+1e-6, m) - hz_s_pos(tau-1e-6, m)) / 2e-6
			if math.Abs(d-hz_s_vel(tau, m)) > 1e-4 {
				t.Errorf("derivative mismatch at %v: %v vs %v", tau, d, hz_s_vel(tau, m))
			}
		}
	}
}

func TestHzDragStream(t *testing.T) {
	p := hz_default_params()
	r := hz_new_rng(6)
	var fastN, slowN, fastOver int
	var minOv, maxOv = 1e9, 0.0
	var rates []float64
	for i := 0; i < 2000; i++ {
		a := hz_pt{r.uni(100, 2400), r.uni(100, 1500)}
		ang := r.uni(0, 2*math.Pi)
		l := r.uni(250, 1100)
		b := hz_pt{a.x + l*math.Cos(ang), a.y + l*math.Sin(ang)}
		fast := i%2 == 0
		total := l / 2.2 // px/ms 2.2 -> fast
		if !fast {
			total = l / 0.6
		}
		ss := hz_gen_drag(r, &p, p.Drag, 1, []hz_pt{a, b}, total)
		first, last := ss[0], ss[len(ss)-1]
		if first.kind != TouchActionRequire || first.dx != a.x || first.dy != a.y {
			t.Fatalf("start %+v", first)
		}
		if last.kind != TouchActionRelease || math.Hypot(last.dx-b.x, last.dy-b.y) > 1e-9 {
			t.Fatalf("end %+v want %+v", last, b)
		}
		dir := b.sub(a).unit()
		maxProj := -1e9
		for j, s := range ss {
			if j > 0 && s.at < ss[j-1].at {
				t.Fatalf("time went backwards")
			}
			pr := hz_pt{s.dx, s.dy}.sub(b)
			maxProj = math.Max(maxProj, pr.x*dir.x+pr.y*dir.y)
			if s.pressure < 0 || s.pressure > 255 {
				t.Fatalf("pressure %d", s.pressure)
			}
		}
		if fast {
			fastN++
			ov := maxProj / l
			// jitter is at most 2px sideways and Bezier legs bend, so allow 1.5% slack
			if ov > p.OvershootMin*0.9 {
				fastOver++
			}
			minOv, maxOv = math.Min(minOv, ov), math.Max(maxOv, ov)
			if ov > p.OvershootMax+0.01 {
				t.Fatalf("overshoot %v too large", ov)
			}
		} else {
			slowN++
			if maxProj > 3 {
				t.Fatalf("slow drag overshoots by %v px", maxProj)
			}
		}
		// sample rate in the motion phase
		for j := 1; j < len(ss)-1; j++ {
			rates = append(rates, 1000/(ss[j].at-ss[j-1].at))
		}
	}
	if fastOver < fastN*95/100 {
		t.Errorf("only %d/%d fast drags overshoot", fastOver, fastN)
	}
	sort.Float64s(rates)
	t.Logf("overshoot (fraction of length) min=%.3f max=%.3f; sample rate p1=%.0f p50=%.0f p99=%.0f Hz",
		minOv, maxOv, rates[len(rates)/100], rates[len(rates)/2], rates[len(rates)*99/100])
	if rates[len(rates)/100] < 50 {
		t.Errorf("rate floor %v", rates[len(rates)/100])
	}
}

func TestHzDragJitterAndRateTrackSpeed(t *testing.T) {
	p := hz_default_params()
	r := hz_new_rng(8)
	// straight-ish long slow drag: orthogonal deviation from the Bezier is bounded by jitter amp
	var corr [3]float64
	var n float64
	var sx, sy, sxx, syy, sxy float64
	for i := 0; i < 300; i++ {
		a, b := hz_pt{200, 800}, hz_pt{1800, 800}
		ss := hz_gen_drag(r, &p, p.Drag, 1, []hz_pt{a, b}, 700)
		for j := 2; j < len(ss)-2; j++ {
			dt := ss[j].at - ss[j-1].at
			if dt <= 0 {
				continue
			}
			if ss[j].dx < a.x+5 || ss[j].dx > b.x-5 { // motion phase only
				continue
			}
			v := math.Hypot(ss[j].dx-ss[j-1].dx, ss[j].dy-ss[j-1].dy) / dt
			x, y := v, 1000/dt
			sx, sy, sxx, syy, sxy, n = sx+x, sy+y, sxx+x*x, syy+y*y, sxy+x*y, n+1
		}
	}
	c := (n*sxy - sx*sy) / math.Sqrt((n*sxx-sx*sx)*(n*syy-sy*sy))
	corr[0] = c
	t.Logf("corr(speed, sample rate) = %.2f", c)
	if c < 0.3 {
		t.Errorf("sample rate does not follow speed: corr %v", c)
	}
}

func hz_engine_for_test() *hz_engine {
	return hz_new_engine(99, hz_default_params(), nil, nil)
}

func TestHzMisclickRateAndGeometry(t *testing.T) {
	h := hz_engine_for_test()
	t0 := time.Unix(1_000_000, 0)
	const n = 1000000
	cnt := 0
	for i := 0; i < n; i++ {
		d := h.decide_tap("k", t0.Add(time.Duration(i)*2*time.Second), hz_tap_opts{misclick: true})
		if d.decoy {
			cnt++
			rad := math.Hypot(d.dx, d.dy)
			if rad < 3-1e-9 || rad > 12+1e-9 {
				t.Fatalf("decoy radius %v", rad)
			}
			gap := float64(d.second.Sub(d.start)) / 1e6
			if gap < 180-1e-6 || gap > 350+20+1e-6 { // plus at most one stagger gap
				t.Fatalf("decoy gap %v", gap)
			}
		}
	}
	rate := float64(cnt) / n
	sd := math.Sqrt(0.008 * 0.992 / n)
	t.Logf("misclick rate %.5f (expected 0.008, 4 sigma = %.5f)", rate, 4*sd)
	if math.Abs(rate-0.008) > 4*sd {
		t.Errorf("misclick rate %v", rate)
	}
}

func TestHzFloorFatigueStagger(t *testing.T) {
	h := hz_engine_for_test()
	t0 := time.Unix(2_000_000, 0)
	// floor: second tap 100 ms after the first is delayed 50..150 ms; 200 ms after is not
	for i := 0; i < 2000; i++ {
		base := t0.Add(time.Duration(i) * 10 * time.Second)
		h.decide_tap("f", base, hz_tap_opts{floor: true})
		d := h.decide_tap("f", base.Add(100*time.Millisecond), hz_tap_opts{floor: true})
		delay := float64(d.start.Sub(base.Add(100*time.Millisecond))) / 1e6
		if delay < 50-1e-6 || delay > 150*d.f+1e-6 {
			t.Fatalf("floor delay %v", delay)
		}
		d2 := h.decide_tap("f", base.Add(400*time.Millisecond), hz_tap_opts{floor: true})
		if dly := float64(d2.start.Sub(base.Add(400*time.Millisecond))) / 1e6; dly > p20(h) {
			t.Fatalf("no floor expected, delayed %v", dly)
		}
	}
	// fatigue: continuous activity, one tap a minute
	h = hz_engine_for_test()
	want := map[int]float64{0: 1, 15: 1.02, 60: 1.08, 225: 1.3, 300: 1.3}
	for m := 0; m <= 300; m++ {
		d := h.decide_tap("x", t0.Add(time.Duration(m)*time.Minute), hz_tap_opts{})
		if w, ok := want[m]; ok && math.Abs(d.f-w) > 1e-9 {
			t.Errorf("fatigue at %d min = %v want %v", m, d.f, w)
		}
	}
	// idle longer than IdleResetMin restarts the session
	if d := h.decide_tap("x", t0.Add(400*time.Minute), hz_tap_opts{}); d.f != 1 {
		t.Errorf("fatigue after idle %v", d.f)
	}
	// stagger: four touches requested at the same instant
	h = hz_engine_for_test()
	now := t0
	var st []time.Time
	for i := 0; i < 4; i++ {
		st = append(st, h.decide_tap("s"+string(rune('a'+i)), now, hz_tap_opts{}).start)
	}
	if !st[0].Equal(now) {
		t.Errorf("first touch must not wait")
	}
	for i := 1; i < 4; i++ {
		gap := float64(st[i].Sub(st[i-1])) / 1e6
		if gap < 8-1e-6 || gap > 20+1e-6 {
			t.Errorf("stagger gap %v", gap)
		}
	}
}

func p20(h *hz_engine) float64 { return 20 } // only a stagger gap may move an unconstrained tap

func TestHzNoClockwork(t *testing.T) {
	h := hz_engine_for_test()
	t0 := time.Unix(3_000_000, 0)
	var starts []time.Time
	for i := 0; i < 5000; i++ { // perfectly regular 200 ms input
		d := h.decide_tap("c", t0.Add(time.Duration(i)*200*time.Millisecond), hz_tap_opts{floor: true})
		starts = append(starts, d.start)
	}
	var ivs []float64
	for i := 1; i < len(starts); i++ {
		ivs = append(ivs, float64(starts[i].Sub(starts[i-1]))/1e6)
	}
	for i := 1; i < len(ivs); i++ {
		if math.Abs(ivs[i]-ivs[i-1]) < h.p.ClockEpsMs-1e-9 {
			t.Fatalf("clockwork at %d: %v then %v", i, ivs[i-1], ivs[i])
		}
	}
	var s, s2 float64
	for _, v := range ivs {
		s, s2 = s+v, s2+v*v
	}
	m := s / float64(len(ivs))
	t.Logf("regular 200 ms input -> output interval mean %.1f sd %.2f ms", m, math.Sqrt(s2/float64(len(ivs))-m*m))
}

type hz_rec struct {
	mu  sync.Mutex
	ev  []hz_recEv
	t0  time.Time
	nid int32
}
type hz_recEv struct {
	at       float64
	kind     string
	id       int32
	x, y     float64
	major    int32
	pressure int32
}

func (r *hz_rec) add(k string, id int32, x, y float64, m, p int32) {
	r.mu.Lock()
	r.ev = append(r.ev, hz_recEv{float64(time.Since(r.t0)) / 1e6, k, id, x, y, m, p})
	r.mu.Unlock()
}
func (r *hz_rec) hz_require(x, y float64, m, p int32) int32 {
	r.mu.Lock()
	id := r.nid
	r.nid++
	r.mu.Unlock()
	r.add("down", id, x, y, m, p)
	return id
}
func (r *hz_rec) hz_move(id int32, x, y float64, m, p int32) { r.add("move", id, x, y, m, p) }
func (r *hz_rec) hz_release(id int32)                        { r.add("up", id, 0, 0, 0, 0) }

func TestHzMultiTouchIndependentAndStaggered(t *testing.T) {
	rec := &hz_rec{t0: time.Now()}
	h := hz_new_engine(5, hz_default_params(), rec, nil)
	var hs []*hz_held
	for i := 0; i < 4; i++ {
		hs = append(hs, h.hold_begin(500+float64(i)*100, 500))
	}
	time.Sleep(250 * time.Millisecond)
	for i := len(hs) - 1; i >= 0; i-- {
		hs[i].release()
	}
	for _, hd := range hs {
		<-hd.done
	}
	downs := map[int32]float64{}
	ups := map[int32]float64{}
	maj := map[int32]int32{}
	for _, e := range rec.ev {
		switch e.kind {
		case "down":
			downs[e.id] = e.at
			maj[e.id] = e.major
		case "up":
			ups[e.id] = e.at
		}
	}
	if len(downs) != 4 || len(ups) != 4 {
		t.Fatalf("downs=%d ups=%d", len(downs), len(ups))
	}
	var d []float64
	for i := int32(0); i < 4; i++ {
		d = append(d, downs[i])
	}
	sort.Float64s(d)
	for i := 1; i < 4; i++ {
		if gap := d[i] - d[i-1]; gap < 6 || gap > 24 { // 8..20 ms plus timer slop
			t.Errorf("down gap %.1f ms", gap)
		}
	}
	for id := int32(0); id < 4; id++ {
		if ups[id]-downs[id] < 45-2 {
			t.Errorf("slot %d contact %.1f ms", id, ups[id]-downs[id])
		}
	}
	if maj[0] == maj[1] && maj[1] == maj[2] && maj[2] == maj[3] {
		t.Errorf("slots share one size")
	}
}

func TestHzTapRealtimePlayback(t *testing.T) {
	rec := &hz_rec{t0: time.Now()}
	h := hz_new_engine(11, hz_default_params(), rec, nil)
	h.misclick_enabled = false
	h.tap("a", 300, 300, hz_tap_opts{})
	var down, up float64
	for _, e := range rec.ev {
		if e.kind == "down" {
			down = e.at
		}
		if e.kind == "up" {
			up = e.at
		}
	}
	if c := up - down; c < 44 || c > 410 {
		t.Errorf("contact %v ms", c)
	}
	if down > 5 {
		t.Errorf("isolated tap was delayed %v ms", down)
	}
}

func TestHzSlotAttrsVary(t *testing.T) {
	a := hz_new_slot_attrs(1, hz_default_params())
	seen := map[int32]bool{}
	for i := 0; i < 50; i++ {
		m, p := a.value(int32(i%10), true)
		if m < 1 || p < 1 || p > 255 {
			t.Fatalf("range %d %d", m, p)
		}
		seen[m] = true
	}
	if len(seen) < 10 {
		t.Errorf("sizes barely vary across touches: %d distinct", len(seen))
	}
	// within one touch the values stay almost constant
	_, p0 := a.value(3, true)
	lo, hi := p0, p0
	for i := 0; i < 200; i++ {
		_, p := a.value(3, false)
		if p < lo {
			lo = p
		}
		if p > hi {
			hi = p
		}
	}
	if float64(hi-lo) > 0.12*float64(p0) {
		t.Errorf("pressure of one touch moved %d..%d", lo, hi)
	}
}

// ---- slow noise, per class budgets, spectral checks ----

func hz_fft(re, im []float64) {
	n := len(re)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}
	for l := 2; l <= n; l <<= 1 {
		ang := -2 * math.Pi / float64(l)
		wr, wi := math.Cos(ang), math.Sin(ang)
		for i := 0; i < n; i += l {
			cr, ci := 1.0, 0.0
			for k := 0; k < l/2; k++ {
				ur, ui := re[i+k], im[i+k]
				vr := re[i+k+l/2]*cr - im[i+k+l/2]*ci
				vi := re[i+k+l/2]*ci + im[i+k+l/2]*cr
				re[i+k], im[i+k] = ur+vr, ui+vi
				re[i+k+l/2], im[i+k+l/2] = ur-vr, ui-vi
				cr, ci = cr*wr-ci*wi, cr*wi+ci*wr
			}
		}
	}
}

// hz_energy_above returns the share of spectral energy above f0 Hz summed over
// all sequences (mean removed, Hann window, DC bin excluded).
func hz_energy_above(seqs [][]float64, fs, f0 float64) float64 {
	n := len(seqs[0])
	var tot, hi float64
	re, im := make([]float64, n), make([]float64, n)
	for _, s := range seqs {
		var m float64
		for _, v := range s {
			m += v
		}
		m /= float64(n)
		for i, v := range s {
			w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n-1))
			re[i], im[i] = (v-m)*w, 0
		}
		hz_fft(re, im)
		for k := 1; k <= n/2; k++ {
			e := re[k]*re[k] + im[k]*im[k]
			tot += e
			if float64(k)*fs/float64(n) > f0 {
				hi += e
			}
		}
	}
	return hi / tot
}

func hz_pct(xs []float64, q float64) float64 {
	c := append([]float64(nil), xs...)
	sort.Float64s(c)
	return c[int(q*float64(len(c)-1))]
}

func hz_var(xs []float64) float64 {
	var s, s2 float64
	for _, v := range xs {
		s, s2 = s+v, s2+v*v
	}
	n := float64(len(xs))
	return s2/n - (s/n)*(s/n)
}

// hz_resample linearly interpolates a (time, value) stream onto a uniform grid.
func hz_resample(ts, vs []float64, dt float64, n int) []float64 {
	out := make([]float64, n)
	j := 0
	for i := range out {
		t := float64(i) * dt
		for j+1 < len(ts) && ts[j+1] < t {
			j++
		}
		if j+1 >= len(ts) || ts[j+1] == ts[j] {
			out[i] = vs[len(vs)-1]
			continue
		}
		f := hz_clamp((t-ts[j])/(ts[j+1]-ts[j]), 0, 1)
		out[i] = vs[j]*(1-f) + vs[j+1]*f
	}
	return out
}

func TestHzProfilesAndScale(t *testing.T) {
	full, comp := hz_profile("full"), hz_profile("competitive")
	for _, c := range [][2]hz_class{{full.Click, comp.Click}, {full.Press, comp.Press}, {full.Wheel, comp.Wheel}, {full.Drag, comp.Drag}} {
		if math.Abs(c[0].DriftBound/c[1].DriftBound-1.5) > 1e-9 || math.Abs(c[0].DriftSigma/c[1].DriftSigma-1.5) > 1e-9 || math.Abs(c[0].PressSd/c[1].PressSd-1.5) > 1e-9 {
			t.Errorf("full is not competitive x1.5: %+v vs %+v", c[0], c[1])
		}
	}
	if comp.Click.DriftBound != 1 || comp.Press.DriftBound != 0.5 || comp.Wheel.DriftBound != 0.5 || comp.Drag.DriftBound != 0.5 {
		t.Errorf("competitive bounds %v %v %v %v", comp.Click.DriftBound, comp.Press.DriftBound, comp.Wheel.DriftBound, comp.Drag.DriftBound)
	}
	// DRIFT_SCALE scales the bound, 0 freezes
	r := hz_new_rng(1)
	w := comp.Wheel
	w.Scale = 0.3
	n := w.drift_noise(r, 1)
	var m float64
	for tm := 0.0; tm < 60000; tm += 4 {
		m = math.Max(m, math.Abs(n.at(tm)))
	}
	if m > 0.15+1e-9 || m < 0.05 {
		t.Errorf("scaled wheel max %v, want <= 0.15", m)
	}
	w.Scale = 0
	z := w.drift_noise(r, 1)
	for tm := 0.0; tm < 5000; tm += 4 {
		if z.at(tm) != 0 {
			t.Fatal("scale 0 must freeze drift")
		}
	}
}

func TestHzClickHoldSpec(t *testing.T) {
	p := hz_profile("competitive")
	const n, N = 10000, 512 // 512 samples at 8 ms = 4.096 s
	r := hz_new_rng(21)
	var xs, ys [][]float64
	var maxabs, x500, x2000, x4000 []float64
	over500 := 0
	for i := 0; i < n; i++ {
		fr := r.fork()
		g := hz_new_touch_gen(fr, &p, hz_sample_plan(fr, &p, 1, -1), p.Click, true)
		var ts, dx, dy []float64
		for {
			s, _ := g.next()
			ts, dx, dy = append(ts, s.at), append(dx, s.dx), append(dy, s.dy)
			if s.at > 4200 {
				break
			}
		}
		x, y := hz_resample(ts, dx, 8, N), hz_resample(ts, dy, 8, N)
		xs, ys = append(xs, x), append(ys, y)
		m := 0.0
		for k := range x {
			m = math.Max(m, math.Max(math.Abs(x[k]), math.Abs(y[k])))
		}
		maxabs = append(maxabs, m)
		x500, x2000, x4000 = append(x500, x[62]), append(x2000, x[250]), append(x4000, x[N-1])
		if math.Abs(x[62]) > 1.5 || math.Abs(y[62]) > 1.5 {
			over500++
		}
	}
	p99 := hz_pct(maxabs, 0.99)
	hi5 := hz_energy_above(xs, 125, 5)
	t.Logf("CLICK hold: p99 amplitude %.3f px, energy above 5 Hz %.4f, within 1.5px at 500ms %.2f%%, var(2s)=%.3f var(4s)=%.3f",
		p99, hi5, 100*(1-float64(over500)/n), hz_var(x2000), hz_var(x4000))
	if p99 > 1.5 {
		t.Errorf("p99 amplitude %v", p99)
	}
	if hi5 >= 0.05 {
		t.Errorf("energy above 5 Hz %v", hi5)
	}
	if float64(over500)/n > 0.05 {
		t.Errorf("%d holds left 1.5px at 500ms", over500)
	}
	if hz_var(x4000) > 1.5*hz_var(x2000) { // a random walk would double
		t.Errorf("not mean reverting: var(4s)/var(2s) = %v", hz_var(x4000)/hz_var(x2000))
	}
	if sd := math.Sqrt(hz_var(x4000)); sd < 0.15 {
		t.Errorf("drift is frozen, sd %v", sd)
	}
}

func TestHzWheelHoldSpec(t *testing.T) {
	p := hz_profile("competitive")
	const n, N = 10000, 512 // 512 samples at 10 ms = 5.12 s
	r := hz_new_rng(22)
	var xs [][]float64
	var maxabs, x2500, x5000 []float64
	out := 0
	for i := 0; i < n; i++ {
		d := hz_new_drift2(r.fork(), p.Wheel)
		x := make([]float64, N)
		m := 0.0
		var lx, ly float64
		for k := 0; k < N; k++ {
			lx, ly = d.at(float64(k) * 10)
			x[k] = lx
			m = math.Max(m, math.Max(math.Abs(lx), math.Abs(ly)))
		}
		xs = append(xs, x)
		maxabs = append(maxabs, m)
		x2500, x5000 = append(x2500, x[250]), append(x5000, x[500])
		if math.Abs(lx) > 1 || math.Abs(ly) > 1 {
			out++
		}
	}
	p99 := hz_pct(maxabs, 0.99)
	hi2 := hz_energy_above(xs, 100, 2)
	t.Logf("WHEEL hold: p99 amplitude %.3f px, energy above 2 Hz %.4f, outside 1px at 5s %d, sd(5s)=%.3f var ratio=%.2f",
		p99, hi2, out, math.Sqrt(hz_var(x5000)), hz_var(x5000)/hz_var(x2500))
	if p99 > 1 {
		t.Errorf("p99 amplitude %v", p99)
	}
	if hi2 >= 0.05 {
		t.Errorf("energy above 2 Hz %v", hi2)
	}
	if float64(out)/n > 0.05 {
		t.Errorf("%d holds ended outside 1px", out)
	}
	if hz_var(x5000) > 1.5*hz_var(x2500) {
		t.Errorf("not mean reverting: %v", hz_var(x5000)/hz_var(x2500))
	}
	if sd := math.Sqrt(hz_var(x5000)); sd < 0.05 {
		t.Errorf("wheel drift frozen, sd %v", sd)
	}
}

func TestHzPressureStability(t *testing.T) {
	p := hz_profile("competitive")
	r := hz_new_rng(23)
	for _, c := range []struct {
		name  string
		cls   hz_class
		maxSd float64
	}{{"click", p.Click, 0.05}, {"press", p.Press, 0.03}, {"wheel", p.Wheel, 0.02}} {
		var all []float64
		var seqs [][]float64
		for i := 0; i < 2000; i++ {
			n := c.cls.press_noise(r.fork())
			s := make([]float64, 512)
			for k := range s {
				s[k] = n.at(float64(k) * 10)
			}
			seqs = append(seqs, s)
			all = append(all, s[64:]...)
		}
		sd := math.Sqrt(hz_var(all))
		hi5, hi2 := hz_energy_above(seqs, 100, 5), hz_energy_above(seqs, 100, 2)
		t.Logf("pressure %s: sd %.4f of peak, energy above 5 Hz %.4f, above 2 Hz %.4f", c.name, sd, hi5, hi2)
		if sd > c.maxSd {
			t.Errorf("%s pressure sd %v > %v", c.name, sd, c.maxSd)
		}
		if hi5 >= 0.05 {
			t.Errorf("%s pressure energy above 5 Hz %v", c.name, hi5)
		}
	}
}

func TestHzDragWobble(t *testing.T) {
	p := hz_profile("competitive")
	r := hz_new_rng(24)
	var seqs [][]float64
	var maxabs []float64
	for i := 0; i < 5000; i++ {
		n := p.Drag.drift_noise(r.fork(), 1)
		s := make([]float64, 512)
		m := 0.0
		for k := range s {
			s[k] = n.at(float64(k) * 8)
			m = math.Max(m, math.Abs(s[k]))
		}
		seqs, maxabs = append(seqs, s), append(maxabs, m)
	}
	p99, hi5 := hz_pct(maxabs, 0.99), hz_energy_above(seqs, 125, 5)
	t.Logf("DRAG wobble: p99 %.3f px, energy above 5 Hz %.4f", p99, hi5)
	if p99 > 0.5+1e-9 || hi5 >= 0.05 {
		t.Errorf("drag wobble p99 %v hi5 %v", p99, hi5)
	}
}

func TestHzButterworthResponse(t *testing.T) {
	// gain at fc is -3 dB, a decade above it is ~ -40 dB
	f := hz_new_butter2(5, 250)
	gain := func(hz float64) float64 {
		g := hz_new_butter2(5, 250)
		var peak float64
		for i := 0; i < 5000; i++ {
			y := g.step(math.Sin(2 * math.Pi * hz * float64(i) / 250))
			if i > 2500 {
				peak = math.Max(peak, math.Abs(y))
			}
		}
		return peak
	}
	_ = f
	if g := gain(5); math.Abs(g-1/math.Sqrt2) > 0.02 {
		t.Errorf("gain at fc %v", g)
	}
	if g := gain(50); g > 0.02 {
		t.Errorf("gain at 10x fc %v", g)
	}
	if g := gain(0.5); g < 0.99 {
		t.Errorf("passband gain %v", g)
	}
}
