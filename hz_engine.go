package main

import (
	"math"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// hz_backend is the narrow surface the engine needs from the touch layer.
// x,y are px in the mapper's rel-screen space (floats, so sub-pixel drift is kept).
type hz_backend interface {
	hz_require(x, y float64, major int32) int32
	hz_move(id int32, x, y float64, major int32)
	hz_release(id int32)
}

type hz_clock interface {
	now() time.Time
	sleep_until(t time.Time)
}

type hz_real_clock struct{}

func (hz_real_clock) now() time.Time { return time.Now() }
func (hz_real_clock) sleep_until(t time.Time) {
	if d := time.Until(t); d > 0 {
		time.Sleep(d)
	}
}

type hz_key_state struct {
	last_arrival  time.Time
	last_start    time.Time
	last_interval float64
}

type hz_engine struct {
	p                hz_params
	be               hz_backend
	clk              hz_clock
	mu               sync.Mutex
	rng              *hz_rng
	sess             time.Time // session start
	act              time.Time // last activity
	next_free        time.Time // stagger gate
	keys             map[string]*hz_key_state
	misclick_enabled bool
	scales           [4]atomic.Uint64 // DRIFT_SCALE per class as float64 bits
	sc               hz_scroller      // wheel notches to thumb swipes (hz_scroll.go)
}

func hz_new_engine(seed uint64, p hz_params, be hz_backend, clk hz_clock) *hz_engine {
	if seed == 0 {
		seed = uint64(time.Now().UnixNano()) ^ uint64(os.Getpid())<<32
	}
	if clk == nil {
		clk = hz_real_clock{}
	}
	h := &hz_engine{p: p, be: be, clk: clk, rng: hz_new_rng(seed), keys: map[string]*hz_key_state{}, misclick_enabled: true}
	for i := range h.scales {
		h.scales[i].Store(math.Float64bits(1))
	}
	return h
}

// inherit carries the session clock, rng, per key history and stagger gate of
// a previous engine over a config hot reload.
func (h *hz_engine) inherit(o *hz_engine) {
	o.mu.Lock()
	defer o.mu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rng, h.sess, h.act, h.next_free, h.keys = o.rng, o.sess, o.act, o.next_free, o.keys
}

const (
	hz_click = iota
	hz_press
	hz_wheel
	hz_drag
)

// set_scales applies the DRIFT_SCALE knob (CLICK, PRESS, WHEEL, DRAG order).
func (h *hz_engine) set_scales(click, press, wheel, drag float64) {
	for i, v := range [4]float64{click, press, wheel, drag} {
		h.scales[i].Store(math.Float64bits(v))
	}
}

// scale returns the live DRIFT_SCALE of one class.
func (h *hz_engine) scale(kind int) float64 {
	return math.Float64frombits(h.scales[kind].Load())
}

// class returns the budgets of one gesture class with the live DRIFT_SCALE.
func (h *hz_engine) class(kind int) hz_class {
	c := [4]hz_class{h.p.Click, h.p.Press, h.p.Wheel, h.p.Drag}[kind]
	c.Scale = math.Float64frombits(h.scales[kind].Load())
	return c
}

func (h *hz_engine) fork() *hz_rng {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rng.fork()
}

// fatigue returns the session multiplier and restarts the session after a long idle.
func (h *hz_engine) fatigue_locked(now time.Time) float64 {
	if h.sess.IsZero() || now.Sub(h.act).Minutes() > h.p.IdleResetMin {
		h.sess = now
	}
	h.act = now
	f := 1 + h.p.FatiguePerQuarterHour*now.Sub(h.sess).Minutes()/15
	return math.Min(f, h.p.FatigueCap)
}

// stagger returns the moment a new touch may go down. Touches requested
// together are spread 8..20ms apart in request order; an isolated touch is
// not delayed at all.
func (h *hz_engine) stagger_locked(now time.Time) time.Time {
	start := now
	if h.next_free.After(now) {
		start = h.next_free
	}
	h.next_free = start.Add(ms(h.rng.uni(h.p.StaggerMin, h.p.StaggerMax)))
	return start
}

func ms(v float64) time.Duration { return time.Duration(v * float64(time.Millisecond)) }

// play runs one touch generator in real time on the calling goroutine.
// base is the touch position in px. rel (may be nil) requests a release.
func (h *hz_engine) play(start time.Time, base hz_pt, g *hz_touch_gen, rel <-chan struct{}) {
	h.clk.sleep_until(start)
	var id int32 = -1
	released := rel == nil
	for {
		s, done := g.next()
		if done {
			return
		}
		due := start.Add(ms(s.at))
		if !released {
			if h.wait_or_release(due, rel) {
				released = true
				g.request_release(float64(h.clk.now().Sub(start)) / 1e6)
				continue // drop the stale sample, the grid now restarts at the release time
			}
		} else {
			h.clk.sleep_until(due)
		}
		x, y := base.x+s.dx, base.y+s.dy
		switch s.kind {
		case TouchActionRequire:
			id = h.be.hz_require(x, y, s.major)
			if id < 0 {
				return
			}
		case TouchActionMove:
			h.be.hz_move(id, x, y, s.major)
		case TouchActionRelease:
			h.be.hz_release(id)
			return
		}
	}
}

// wait_or_release sleeps until due and reports true if rel fired first.
func (h *hz_engine) wait_or_release(due time.Time, rel <-chan struct{}) bool {
	d := time.Until(due)
	if d <= 0 {
		select {
		case <-rel:
			return true
		default:
			return false
		}
	}
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-rel:
		return true
	case <-tm.C:
		return false
	}
}

// play_samples runs a precompiled timeline (drags).
func (h *hz_engine) play_samples(start time.Time, base hz_pt, ss []hz_sample) {
	h.clk.sleep_until(start)
	var id int32 = -1
	for _, s := range ss {
		h.clk.sleep_until(start.Add(ms(s.at)))
		x, y := base.x+s.dx, base.y+s.dy
		switch s.kind {
		case TouchActionRequire:
			if id = h.be.hz_require(x, y, s.major); id < 0 {
				return
			}
		case TouchActionMove:
			h.be.hz_move(id, x, y, s.major)
		case TouchActionRelease:
			h.be.hz_release(id)
			return
		}
	}
}

// tap_opts selects which of the D rules apply to a tap.
type hz_tap_opts struct {
	floor    bool    // apply the 150ms inter-tap floor
	misclick bool    // allow a decoy tap
	fixed_ms float64 // >0 pins the contact length (auto fire)
}

type hz_tap_decision struct {
	start  time.Time
	f      float64 // fatigue multiplier
	decoy  bool
	dx, dy float64
	second time.Time // start of the intended tap after a decoy
}

// decide_tap makes every random and stateful choice for one tap (rules D and
// E, stagger from C) without sleeping, so tests can feed it synthetic time.
func (h *hz_engine) decide_tap(key string, now time.Time, o hz_tap_opts) hz_tap_decision {
	h.mu.Lock()
	defer h.mu.Unlock()
	d := hz_tap_decision{f: h.fatigue_locked(now)}
	ks := h.keys[key]
	if ks == nil {
		ks = &hz_key_state{}
		h.keys[key] = ks
	}
	delay := 0.0
	if o.floor && !ks.last_arrival.IsZero() && float64(now.Sub(ks.last_arrival))/1e6 < h.p.FloorMs {
		delay = h.rng.uni(h.p.FloorDelayMin, h.p.FloorDelayMax) * d.f
	}
	ks.last_arrival = now
	d.decoy = o.misclick && h.misclick_enabled && h.rng.f64() < h.p.MisclickP
	var gap float64
	if d.decoy {
		ang := h.rng.uni(0, 2*math.Pi)
		rad := h.rng.uni(h.p.MisclickMinPx, h.p.MisclickMaxPx)
		d.dx, d.dy = rad*math.Cos(ang), rad*math.Sin(ang)
		gap = h.rng.uni(h.p.MisclickGapMin, h.p.MisclickGapMax)
	}
	start := h.stagger_locked(now.Add(ms(delay)))
	// E: never repeat the previous start to start interval to within ClockEpsMs
	if !ks.last_start.IsZero() {
		iv := float64(start.Sub(ks.last_start)) / 1e6
		if math.Abs(iv-ks.last_interval) < h.p.ClockEpsMs {
			base, iv0 := start, iv
			for try := 0; try < 8; try++ {
				dd := h.rng.uni(h.p.ClockDitherMin, h.p.ClockDitherMax)
				start, iv = base.Add(ms(dd)), iv0+dd
				if math.Abs(iv-ks.last_interval) >= h.p.ClockEpsMs {
					break
				}
			}
		}
		ks.last_interval = iv
	}
	ks.last_start = start
	d.start = start
	if d.decoy {
		d.second = h.stagger_locked(start.Add(ms(gap)))
	}
	return d
}

// tap blocks until the tap (and its decoy, if any) has been fully injected.
// x,y are the intended target in px.
func (h *hz_engine) tap(key string, x, y float64, o hz_tap_opts) {
	d := h.decide_tap(key, h.clk.now(), o)
	run := func(begin time.Time, px, py float64) {
		r := h.fork()
		pl := hz_sample_plan(r, &h.p, h.class(hz_click), d.f, o.fixed_ms)
		h.play(begin, hz_pt{px, py}, hz_new_touch_gen(r, &h.p, pl, h.class(hz_click), true), nil)
	}
	if !d.decoy {
		run(d.start, x, y)
		return
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); run(d.start, x+d.dx, y+d.dy) }()
	run(d.second, x, y)
	wg.Wait()
}

// hz_held is an open ended touch (PRESS, MULT_PRESS).
type hz_held struct {
	rel  chan struct{}
	done chan struct{}
}

// hold_begin starts a touch that stays down until release(). Returns at once.
func (h *hz_engine) hold_begin(x, y float64) *hz_held {
	now := h.clk.now()
	h.mu.Lock()
	f := h.fatigue_locked(now)
	start := h.stagger_locked(now)
	h.mu.Unlock()
	r := h.fork()
	pl := hz_sample_plan(r, &h.p, h.class(hz_press), f, -1)
	hd := &hz_held{rel: make(chan struct{}, 1), done: make(chan struct{})}
	go func() {
		defer close(hd.done)
		h.play(start, hz_pt{x, y}, hz_new_touch_gen(r, &h.p, pl, h.class(hz_press), true), hd.rel)
	}()
	return hd
}

func (hd *hz_held) release() {
	select {
	case hd.rel <- struct{}{}:
	default:
	}
}

// drag blocks until the swipe is done. pts are px, first = start, last = destination.
func (h *hz_engine) drag(pts []hz_pt, total_ms float64) {
	now := h.clk.now()
	h.mu.Lock()
	f := h.fatigue_locked(now)
	start := h.stagger_locked(now)
	h.mu.Unlock()
	r := h.fork()
	ss := hz_gen_drag(r, &h.p, h.class(hz_drag), f, pts, total_ms)
	if len(ss) == 0 {
		return
	}
	h.play_samples(start, hz_pt{}, ss)
}

// auto_fire_times jitters configured auto fire timings (E). The configured
// numbers stay the centre; fatigue stretches them like any other timing.
func (h *hz_engine) auto_fire_times(down_ms, interval_ms float64) (float64, float64) {
	now := h.clk.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.fatigue_locked(now)
	d := down_ms * f * math.Exp(0.12*h.rng.norm())
	iv := interval_ms * f * math.Exp(0.12*h.rng.norm())
	if h.p.GapEnabled {
		// repeat cadence of a real thumb: lognormal through the measured p50 and
		// p95 of the inter touch gap, cut off at 3 x p95 (the capture's own max is
		// 4.9 s against a p95 of 1.65 s), never faster than the configured interval
		sigma := math.Log(h.p.GapP95/h.p.GapP50) / 1.645
		gap := hz_trunc(h.p.GapMin, 3*h.p.GapP95, func() float64 { return h.rng.lognorm(math.Log(h.p.GapP50), sigma) })
		iv = math.Max(gap*f, interval_ms*f)
	}
	return math.Max(d, 12), math.Max(iv, 1)
}

// stagger_pause is the gap between consecutive releases of a multi finger key.
func (h *hz_engine) stagger_pause() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return ms(h.rng.uni(h.p.StaggerMin, h.p.StaggerMax))
}
