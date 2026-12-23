package main

import (
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// hz_range is a peak window for TOUCH_MAJOR in raw axis units.
type hz_range struct{ Min, Max, Mean float64 }

// All humanizer tunables live here. Contact statistics come from real finger
// captures (touch_profile.json), see hz_load_profile. Values marked
// UNCALIBRATED are my defaults, not measurements.
type hz_params struct {
	// A: tap length, truncated normal in ms
	TapMean, TapSd float64
	TapMin, TapMax float64
	// touch signature: pressure is a fixed 1 while down (written by the
	// uinput backend), TOUCH_MAJOR ramps up, holds and ramps down
	MajorAxisMax                   float64 // declared ABS_MT_TOUCH_MAJOR max
	MajorRampUpMs, MajorRampDownMs float64
	MajorStartMin, MajorStartMax   float64
	MajorHoldSd, MajorHoldLow      float64
	MajorHoldStepMs                float64
	TickMs, TickJit                float64 // emit grid and its relative jitter
	MinContactMs                   float64 // shortest contact of a released hold
	// per gesture class budgets
	Click, Press, Wheel, Drag hz_class
	// B: drag
	DragBezierMin, DragBezierMax   int
	DragSideMin, DragSideMax       float64
	DragPeakMin, DragPeakMax       float64
	DragHzMin, DragHzMax           float64
	DragHzRefSpeed                 float64 // px/ms that maps to DragHzMax (UNCALIBRATED)
	DragFastSpeed                  float64 // mean px/ms that counts as a fast swipe (UNCALIBRATED)
	OvershootMin, OvershootMax     float64
	ReturnMin, ReturnMax           float64
	DragDwellMin, DragDwellMax     float64
	DragEndHoldMin, DragEndHoldMax float64
	// C: multi-touch
	StaggerMin, StaggerMax float64
	// D: session
	FatiguePerQuarterHour float64
	FatigueCap            float64
	IdleResetMin          float64
	MisclickP             float64
	MisclickMinPx         float64
	MisclickMaxPx         float64
	MisclickGapMin        float64
	MisclickGapMax        float64
	FloorMs               float64
	FloorDelayMin         float64
	FloorDelayMax         float64
	// E: anti-clockwork
	ClockEpsMs                     float64
	ClockDitherMin, ClockDitherMax float64
	// repeat taps (auto fire) from the real inter-touch gap distribution
	GapEnabled             bool
	GapMin, GapP50, GapP95 float64
}

// hz_competitive_classes are the drift budgets: slow, mean-reverting, hard
// bounded, everything low-passed at or below 5 Hz. Wheel position comes from
// the thumb chain in humanize.go, so that class only carries its peak window.
func hz_competitive_classes() (click, press, wheel, drag hz_class) {
	click = hz_class{DriftBound: 1.0, DriftTheta: 0.4, DriftSigma: 0.3, DriftStepMin: 300, DriftStepMax: 800, DriftCutHz: 4,
		Peak: hz_range{9, 15, 11}, Scale: 1}
	press = hz_class{DriftBound: 0.5, DriftTheta: 0.4, DriftSigma: 0.2, DriftStepMin: 500, DriftStepMax: 1000, DriftCutHz: 3,
		Peak: hz_range{12, 15, 13}, Scale: 1}
	wheel = hz_class{Peak: hz_range{14, 18, 15}, Scale: 1}
	drag = hz_class{DriftBound: 0.5, DriftTheta: 0.4, DriftSigma: 0.2, DriftStepMin: 100, DriftStepMax: 250, DriftCutHz: 3,
		Peak: hz_range{14, 18, 15}, Scale: 1}
	return
}

// hz_default_params is the "full" profile: the competitive drift budgets x1.5.
func hz_default_params() hz_params {
	c, p, w, d := hz_competitive_classes()
	return hz_params{
		TapMean: 82, TapSd: 15, TapMin: 50, TapMax: 150,
		MajorAxisMax:  255, // declared ABS_MT_TOUCH_MAJOR max, Android size = raw/255
		MajorRampUpMs: 50, MajorRampDownMs: 40,
		MajorStartMin: 2, MajorStartMax: 3,
		MajorHoldSd: 2.5, MajorHoldLow: 3, MajorHoldStepMs: 24,
		TickMs: 8, TickJit: 0.12,
		MinContactMs: 45,
		Click:        c.scaled(1.5), Press: p.scaled(1.5), Wheel: w, Drag: d.scaled(1.5),
		DragBezierMin: 2, DragBezierMax: 3,
		DragSideMin: 0.03, DragSideMax: 0.12,
		DragPeakMin: 0.45, DragPeakMax: 0.55,
		DragHzMin: 60, DragHzMax: 144, DragHzRefSpeed: 3.0, DragFastSpeed: 1.5,
		OvershootMin: 0.02, OvershootMax: 0.05,
		ReturnMin: 45, ReturnMax: 90,
		DragDwellMin: 12, DragDwellMax: 30,
		DragEndHoldMin: 10, DragEndHoldMax: 25,
		StaggerMin: 8, StaggerMax: 20,
		FatiguePerQuarterHour: 0.02, FatigueCap: 1.3, IdleResetMin: 5,
		MisclickP: 0.008, MisclickMinPx: 3, MisclickMaxPx: 12,
		MisclickGapMin: 180, MisclickGapMax: 350,
		FloorMs: 150, FloorDelayMin: 50, FloorDelayMax: 150,
		ClockEpsMs: 2, ClockDitherMin: 2, ClockDitherMax: 6,
		GapMin: 50, GapP50: 183, GapP95: 1651,
	}
}

// hz_profile returns the parameter set for a named profile. "competitive"
// keeps the variance but trims everything that costs latency.
func hz_profile(name string) hz_params {
	p := hz_default_params()
	if name == "competitive" {
		p.StaggerMin, p.StaggerMax = 4, 10
		p.FatiguePerQuarterHour = 0
		p.MisclickP = 0
		p.OvershootMin, p.OvershootMax = 0, 0
		p.DragDwellMin, p.DragDwellMax = 4, 10
		p.DragEndHoldMin, p.DragEndHoldMax = 0, 6
		p.ReturnMin, p.ReturnMax = 20, 40
		p.MinContactMs = 30
		p.Click, p.Press, _, p.Drag = hz_competitive_classes()
	}
	return p
}

// hz_touch_plan is everything sampled once per touch.
type hz_touch_plan struct {
	peak      float64 // TOUCH_MAJOR at the top of the contact, raw units
	start     float64 // first TOUCH_MAJOR value
	ramp_up   float64 // ms
	ramp_down float64 // ms
	contact   float64 // total contact ms for a tap, <=0 for an open ended hold
}

// hz_sample_plan draws a plan for a touch of class cls. fixed_ms>0 pins the
// contact length (configured auto fire timings); 0 draws it from the real tap
// distribution scaled by fatigue; <0 makes it open ended.
func hz_sample_plan(r *hz_rng, p *hz_params, cls hz_class, fatigue, fixed_ms float64) hz_touch_plan {
	pl := hz_touch_plan{}
	pk := cls.Peak
	sd := (pk.Max - pk.Min) / 4
	pl.peak = math.Round(hz_trunc(pk.Min, pk.Max, func() float64 { return pk.Mean + sd*r.norm() }))
	pl.start = math.Round(r.uni(p.MajorStartMin, p.MajorStartMax))
	pl.ramp_up = p.MajorRampUpMs * r.uni(0.8, 1.2)
	pl.ramp_down = p.MajorRampDownMs * r.uni(0.8, 1.2)
	switch {
	case fixed_ms > 0:
		pl.contact = fixed_ms
	case fixed_ms == 0:
		pl.contact = hz_trunc(p.TapMin, p.TapMax, func() float64 { return p.TapMean*fatigue + p.TapSd*r.norm() })
	default:
		pl.contact = -1
	}
	if pl.contact > 0 { // ramps must leave room for the top of the contact
		pl.ramp_up = math.Min(pl.ramp_up, 0.55*pl.contact)
		pl.ramp_down = math.Min(pl.ramp_down, 0.4*pl.contact)
	}
	return pl
}

type hz_sample struct {
	at     float64 // ms since touch down
	kind   int8    // TouchActionRequire / TouchActionMove / TouchActionRelease
	dx, dy float64 // px offset from the touch's base position
	major  int32   // TOUCH_MAJOR raw units
}

// hz_touch_gen is the per-touch state machine: RAMP UP -> HOLD -> RAMP DOWN
// -> DONE. It is pure: it only needs the times it is asked about, so tests
// drive it with a virtual clock and the runtime drives it with real sleeps.
type hz_touch_gen struct {
	p          *hz_params
	pl         hz_touch_plan
	r          *hz_rng
	t          float64 // time of the next sample
	started    bool
	done       bool
	release_at float64 // start of ramp down; +Inf while open ended
	dn         *hz_drift2
	dx, dy     float64
	hold_v     float64 // current stepped hold value
	hold_dev   float64
	next_step  float64
	decay_from float64
	decay_set  bool
	last_at    float64
	up_done    bool // the sample at the exact end of the ramp up has been emitted
	fin_done   bool // the sample where the ramp down has reached 1 has been emitted
}

// hz_settle_ms is the last stretch before the release, where TOUCH_MAJOR sits at 1.
const hz_settle_ms = 3.0

// hz_new_touch_gen builds the state machine for one touch of gesture class
// cls. with_drift=false (drags) leaves position to the caller.
func hz_new_touch_gen(r *hz_rng, p *hz_params, pl hz_touch_plan, cls hz_class, with_drift bool) *hz_touch_gen {
	g := &hz_touch_gen{p: p, pl: pl, r: r, release_at: math.Inf(1)}
	if with_drift && cls.DriftBound > 0 {
		g.dn = hz_new_drift2(r, cls)
	}
	if pl.contact > 0 {
		g.release_at = math.Max(pl.ramp_up, pl.contact-pl.ramp_down)
	}
	g.hold_v = pl.peak
	g.next_step = pl.ramp_up + g.hold_interval()
	return g
}

func (g *hz_touch_gen) hold_interval() float64 { return g.p.MajorHoldStepMs * g.r.uni(0.67, 1.25) }

// request_release ends an open ended hold. now is ms since touch down.
func (g *hz_touch_gen) request_release(now float64) {
	if !math.IsInf(g.release_at, 1) {
		return
	}
	g.release_at = math.Max(now, g.p.MinContactMs-g.pl.ramp_down)
	if g.t > g.release_at { // pull the grid back so the ramp down starts on time
		g.t = g.release_at
	}
}

func (g *hz_touch_gen) ramp_v(t float64) float64 {
	return g.pl.start + (g.pl.peak-g.pl.start)*hz_clamp(t/g.pl.ramp_up, 0, 1)
}

// eval returns TOUCH_MAJOR (raw units) at time t and advances the slow noise.
func (g *hz_touch_gen) eval(t float64) float64 {
	pl := g.pl
	var v float64
	switch {
	case t > g.release_at: // ramp down, also when the release comes during the ramp up
		if !g.decay_set {
			g.decay_set = true
			if g.release_at < pl.ramp_up {
				g.decay_from = g.ramp_v(g.release_at)
			} else {
				g.decay_from = g.hold_v
			}
		}
		u := hz_clamp((t-g.release_at)/math.Max(pl.ramp_down-hz_settle_ms, 1), 0, 1)
		v = g.decay_from + (1-g.decay_from)*u
	case t < pl.ramp_up:
		v = g.ramp_v(t)
	default:
		for g.next_step <= t {
			// steps of 16..30 ms; values wander below the peak, never above it,
			// so the peak a capture reads back is the sampled one
			g.hold_dev = hz_clamp(0.5*g.hold_dev+0.866*g.p.MajorHoldSd*g.r.norm(), -g.p.MajorHoldLow, 0)
			g.hold_v = pl.peak + g.hold_dev
			g.next_step += g.hold_interval()
		}
		v = g.hold_v
		if g.dn != nil { // position drifts only while holding and freezes once the ramp down starts
			g.dx, g.dy = g.dn.at(t)
		}
	}
	return hz_clamp(v, 1, g.p.MajorAxisMax)
}

// next returns the next sample. at is its time in ms since touch down.
// Besides the 8 ms grid it emits two samples at exact times, the top of the
// ramp up and the point where the ramp down reaches 1, so the peak and the
// final value of a contact are always present in the stream.
func (g *hz_touch_gen) next() (s hz_sample, done bool) {
	if g.done {
		return hz_sample{}, true
	}
	end := g.release_at + g.pl.ramp_down
	fin := end - hz_settle_ms
	if g.started && g.t >= end && (g.fin_done || fin <= g.last_at) {
		g.done = true
		return hz_sample{at: end, kind: TouchActionRelease, dx: g.dx, dy: g.dy}, false
	}
	at := g.t
	switch {
	case g.started && !g.up_done && at > g.pl.ramp_up && g.pl.ramp_up > g.last_at:
		at, g.up_done = g.pl.ramp_up, true
		g.t = math.Max(g.t, at)
	case g.started && !g.fin_done && !math.IsInf(end, 1) && at > fin && fin > g.last_at:
		at, g.fin_done = fin, true
	default:
		g.t += g.p.TickMs * (1 + g.p.TickJit*(2*g.r.f64()-1))
		if !math.IsInf(g.release_at, 1) && g.t > end {
			g.t = end
		}
	}
	s = hz_sample{at: at, kind: TouchActionMove, dx: g.dx, dy: g.dy, major: int32(math.Round(g.eval(at)))}
	s.dx, s.dy = g.dx, g.dy
	if !g.started {
		g.started = true
		s.kind = TouchActionRequire
	}
	g.last_at = at
	return s, false
}

// hz_slot_attrs gives touches that do not come from the humanizer's own
// gestures (camera look, WASD wheel) a TOUCH_MAJOR that ramps up and holds
// like a real finger. There is no ramp down: their release is not announced.
type hz_slot_attrs struct {
	mu sync.Mutex
	r  *hz_rng
	p  hz_params
	s  [16]struct {
		g  *hz_touch_gen
		t0 time.Time
	}
}

func hz_new_slot_attrs(seed uint64, p hz_params) *hz_slot_attrs {
	return &hz_slot_attrs{r: hz_new_rng(seed ^ 0x5bd1e995), p: p}
}

func (a *hz_slot_attrs) value(id int32, fresh bool) int32 {
	if id < 0 || int(id) >= len(a.s) {
		return 4
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	st := &a.s[id]
	if fresh || st.g == nil {
		r := a.r.fork()
		st.g = hz_new_touch_gen(r, &a.p, hz_sample_plan(r, &a.p, a.p.Wheel, 1, -1), a.p.Wheel, false)
		st.t0 = time.Now()
	}
	return int32(math.Round(st.g.eval(float64(time.Since(st.t0)) / 1e6)))
}

// hz_attrs is set by the handler when the humanizer is enabled.
var hz_attrs atomic.Pointer[hz_slot_attrs]
