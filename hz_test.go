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
			if s.kind != TouchActionRelease && (s.major < 1 || s.major > int32(p.MajorAxisMax)) {
				t.Fatalf("major %d", s.major)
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
	at    float64
	kind  string
	id    int32
	x, y  float64
	major int32
}

func (r *hz_rec) add(k string, id int32, x, y float64, m int32) {
	r.mu.Lock()
	r.ev = append(r.ev, hz_recEv{float64(time.Since(r.t0)) / 1e6, k, id, x, y, m})
	r.mu.Unlock()
}
func (r *hz_rec) hz_require(x, y float64, m int32) int32 {
	r.mu.Lock()
	id := r.nid
	r.nid++
	r.mu.Unlock()
	r.add("down", id, x, y, m)
	return id
}
func (r *hz_rec) hz_move(id int32, x, y float64, m int32) { r.add("move", id, x, y, m) }
func (r *hz_rec) hz_release(id int32)                     { r.add("up", id, 0, 0, 0) }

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
	peak := map[int32]int32{}
	for _, e := range rec.ev {
		switch e.kind {
		case "down":
			downs[e.id] = e.at
			if e.major < 1 || e.major > 12 { // frame 0 of the rise is about 0.64 of the level
				t.Errorf("slot %d first TOUCH_MAJOR %d, want the first rising frame 1..12", e.id, e.major)
			}
		case "move":
			if e.major > peak[e.id] {
				peak[e.id] = e.major
			}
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
	pr := h.p.Press.Level
	for id := int32(0); id < 4; id++ {
		if float64(peak[id]) < pr.Min-1 || float64(peak[id]) > pr.Max+6 { // zigzag excursions above the level window
			t.Errorf("slot %d peak %d outside PRESS window %v..%v", id, peak[id], pr.Min, pr.Max)
		}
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
	for _, c := range [][2]hz_class{{full.Click, comp.Click}, {full.Press, comp.Press}, {full.Drag, comp.Drag}} {
		if math.Abs(c[0].DriftBound/c[1].DriftBound-1.5) > 1e-9 || math.Abs(c[0].DriftSigma/c[1].DriftSigma-1.5) > 1e-9 {
			t.Errorf("full is not competitive x1.5: %+v vs %+v", c[0], c[1])
		}
	}
	if comp.Click.DriftBound != 1 || comp.Press.DriftBound != 0.5 || comp.Drag.DriftBound != 0.5 {
		t.Errorf("competitive bounds %v %v %v", comp.Click.DriftBound, comp.Press.DriftBound, comp.Drag.DriftBound)
	}
	// DRIFT_SCALE scales the bound, 0 freezes
	r := hz_new_rng(1)
	w := comp.Click
	w.Scale = 0.3
	n := w.drift_noise(r, 1)
	var m float64
	for tm := 0.0; tm < 60000; tm += 4 {
		m = math.Max(m, math.Abs(n.at(tm)))
	}
	if m > 0.3+1e-9 || m < 0.1 {
		t.Errorf("scaled click max %v, want <= 0.3", m)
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
		g := hz_new_touch_gen(fr, &p, hz_sample_plan(fr, &p, p.Click, 1, -1), p.Click, true)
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
	d500, d1600 := make([]float64, 0, n), make([]float64, 0, n)
	for i := range xs {
		d500 = append(d500, math.Hypot(xs[i][62], ys[i][62]))
		d1600 = append(d1600, math.Hypot(xs[i][200], ys[i][200]))
	}
	t.Logf("CLICK hold: p99 amplitude %.1f px, energy above 5 Hz %.4f, dist from landing p50/p90 at 0.5 s %.1f/%.1f, at 1.6 s %.1f/%.1f, var(2s)=%.1f var(4s)=%.1f",
		p99, hi5, hz_pct(d500, 0.5), hz_pct(d500, 0.9), hz_pct(d1600, 0.5), hz_pct(d1600, 0.9), hz_var(x2000), hz_var(x4000))
	_ = over500
	// real holds (748 touches of the captures): from the landing p50/p90 are 2/14 px at 0.4 s, 5/26 at 0.8 s,
	// 6/31 at 1.6 s; the thumb never gets further than about 50 px
	if m := hz_pct(d500, 0.5); m < 1 || m > 4 {
		t.Errorf("median distance at 0.5 s %.2f px, real 2..3", m)
	}
	if m := hz_pct(d500, 0.9); m < 8 || m > 24 {
		t.Errorf("p90 distance at 0.5 s %.2f px, real 14..18", m)
	}
	if m, q := hz_pct(d1600, 0.5), hz_pct(d1600, 0.9); m < 3 || m > 11 || q < 18 || q > 45 {
		t.Errorf("distance at 1.6 s p50 %.2f p90 %.2f px, real 6 / 31", m, q)
	}
	if p99 > 60 {
		t.Errorf("p99 amplitude %v", p99)
	}
	if hi5 >= 0.05 { // slides are smooth: no jitter
		t.Errorf("energy above 5 Hz %v", hi5)
	}
	if hz_var(x4000) > 1.8*hz_var(x2000) { // a random walk would double
		t.Errorf("not mean reverting: var(4s)/var(2s) = %v", hz_var(x4000)/hz_var(x2000))
	}
	if sd := math.Sqrt(hz_var(x4000)); sd < 2 {
		t.Errorf("hold is frozen, sd %v", sd)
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
