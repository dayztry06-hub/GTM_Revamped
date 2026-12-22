package main

import (
	"math"
	"sync"
	"sync/atomic"
)

// All humanizer tunables live here. Values marked UNCALIBRATED are my
// defaults, not measurements from a real panel: measure with
// `getevent -lp` / `getevent -lt` on the target device and replace.
type hz_params struct {
	// A: tap
	TapMu, TapSigma    float64 // log-space, ms
	TapMinMs, TapMaxMs float64
	MajorMu, MajorSd   float64
	MajorMin, MajorMax float64
	PressureMax        float64 // declared ABS_MT_PRESSURE max (UNCALIBRATED)
	PeakFromMajor      float64 // peak = PeakFromMajor*major + N(0,PeakSd) (UNCALIBRATED)
	PeakSd             float64
	PeakMin, PeakMax   float64
	RampMin, RampMax   float64 // ms
	DecayMin, DecayMax float64 // ms
	OverMin, OverMax   float64 // ramp overshoot fraction
	OverRelaxMs        float64 // overshoot settles to peak with this time constant
	JitMin, JitMax     float64 // hold pressure jitter amplitude fraction
	DriftLimitPx       float64
	DriftStepPx        float64 // sigma of one 10ms step
	DriftEveryMs       float64
	TickMs, TickJit    float64 // emit grid and its relative jitter
	MinContactMs       float64 // shortest contact a tap or a released hold may have
	MinHoldMs          float64 // shortest flat hold inside a contact
	// B: drag
	DragBezierMin, DragBezierMax   int // control points per leg
	DragSideMin, DragSideMax       float64
	DragPeakMin, DragPeakMax       float64 // where the speed peaks (fraction of time)
	DragJitMinPx, DragJitMaxPx     float64
	DragHzMin, DragHzMax           float64
	DragHzRefSpeed                 float64 // px/ms that maps to DragHzMax (UNCALIBRATED)
	DragFastSpeed                  float64 // mean px/ms that counts as a fast swipe (UNCALIBRATED)
	OvershootMin, OvershootMax     float64 // fraction of path length
	ReturnMin, ReturnMax           float64 // ms
	DragDwellMin, DragDwellMax     float64 // ms between touch down and first motion
	DragEndHoldMin, DragEndHoldMax float64
	// C: multi-touch
	StaggerMin, StaggerMax float64 // ms
	// D: session
	FatiguePerQuarterHour float64
	FatigueCap            float64
	IdleResetMin          float64 // minutes idle before the session clock restarts (my assumption)
	MisclickP             float64
	MisclickMinPx         float64
	MisclickMaxPx         float64
	MisclickGapMin        float64 // ms, decoy start to intended start
	MisclickGapMax        float64
	FloorMs               float64 // input-side interval below which the second tap is delayed
	FloorDelayMin         float64
	FloorDelayMax         float64
	// E: anti-clockwork
	ClockEpsMs                     float64
	ClockDitherMin, ClockDitherMax float64
}

func hz_default_params() hz_params {
	return hz_params{
		TapMu: 4.7, TapSigma: 0.35, TapMinMs: 45, TapMaxMs: 400,
		MajorMu: 130, MajorSd: 25, MajorMin: 60, MajorMax: 220,
		PressureMax: 255, PeakFromMajor: 0.9, PeakSd: 10, PeakMin: 50, PeakMax: 215,
		RampMin: 15, RampMax: 30, DecayMin: 10, DecayMax: 20,
		OverMin: 0.03, OverMax: 0.10, OverRelaxMs: 12,
		JitMin: 0.05, JitMax: 0.10,
		DriftLimitPx: 2, DriftStepPx: 0.8, DriftEveryMs: 10,
		TickMs: 8, TickJit: 0.12,
		MinContactMs: 45, MinHoldMs: 8,
		DragBezierMin: 2, DragBezierMax: 3,
		DragSideMin: 0.03, DragSideMax: 0.12,
		DragPeakMin: 0.45, DragPeakMax: 0.55,
		DragJitMinPx: 1, DragJitMaxPx: 2,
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
	}
}

// hz_touch_plan is everything sampled once per touch.
type hz_touch_plan struct {
	major0  float64
	peak    float64
	ramp    float64 // ms
	decay   float64 // ms
	over    float64
	jit_amp float64
	contact float64 // total contact ms for a tap, <=0 for an open ended hold
}

func hz_smoothstep(u float64) float64 {
	u = hz_clamp(u, 0, 1)
	return u * u * (3 - 2*u)
}

// hz_sample_plan draws a plan. fixed_ms>0 pins the contact length (used for
// configured auto fire timings); fixed_ms==0 draws it from the log-normal;
// fixed_ms<0 makes it open ended. fatigue scales the drawn duration.
func hz_sample_plan(r *hz_rng, p *hz_params, fatigue, fixed_ms float64) hz_touch_plan {
	pl := hz_touch_plan{}
	pl.major0 = hz_trunc(p.MajorMin, p.MajorMax, func() float64 { return p.MajorMu + p.MajorSd*r.norm() })
	pl.peak = hz_trunc(p.PeakMin, p.PeakMax, func() float64 { return p.PeakFromMajor*pl.major0 + p.PeakSd*r.norm() })
	pl.ramp = r.uni(p.RampMin, p.RampMax)
	pl.decay = r.uni(p.DecayMin, p.DecayMax)
	if pl.decay >= pl.ramp { // release is faster than press
		pl.decay = pl.ramp * r.uni(0.5, 0.9)
	}
	pl.over = r.uni(p.OverMin, p.OverMax)
	pl.jit_amp = r.uni(p.JitMin, p.JitMax)
	switch {
	case fixed_ms > 0:
		pl.contact = fixed_ms
	case fixed_ms == 0:
		pl.contact = hz_trunc(p.TapMinMs, p.TapMaxMs, func() float64 { return r.lognorm(p.TapMu, p.TapSigma) * fatigue })
	default:
		pl.contact = -1
	}
	if pl.contact > 0 { // ramp + hold + decay must fit inside the contact
		need := pl.ramp + pl.decay + p.MinHoldMs
		if pl.contact < need {
			k := (pl.contact - p.MinHoldMs) / (pl.ramp + pl.decay)
			if k < 0.2 {
				k = 0.2
			}
			pl.ramp *= k
			pl.decay *= k
		}
	}
	return pl
}

type hz_sample struct {
	at       float64 // ms since touch down
	kind     int8    // TouchActionRequire / TouchActionMove / TouchActionRelease
	dx, dy   float64 // px offset from the touch's base position
	major    int32
	pressure int32
}

// hz_touch_gen is the per-touch state machine: RAMP -> HOLD -> DECAY -> DONE.
// It is pure: it only needs the times it is asked about, so tests drive it with
// a virtual clock and the runtime drives it with real sleeps.
type hz_touch_gen struct {
	p          *hz_params
	pl         hz_touch_plan
	r          *hz_rng
	t          float64 // time of the next sample
	started    bool
	done       bool
	release_at float64 // start of decay; +Inf while open ended
	jit        float64 // AR(1) state in [-1,1]
	dx, dy     float64
	drift_t    float64
	hold_p     float64 // last pressure produced while holding
	decay_from float64
	decay_set  bool
	no_drift   bool
}

func hz_new_touch_gen(r *hz_rng, p *hz_params, pl hz_touch_plan) *hz_touch_gen {
	g := &hz_touch_gen{p: p, pl: pl, r: r, release_at: math.Inf(1)}
	if pl.contact > 0 {
		g.release_at = math.Max(pl.ramp, pl.contact-pl.decay)
	}
	g.hold_p = pl.peak
	return g
}

// request_release ends an open ended hold. now is ms since touch down.
func (g *hz_touch_gen) request_release(now float64) {
	if !math.IsInf(g.release_at, 1) {
		return
	}
	g.release_at = math.Max(now, g.p.MinContactMs-g.pl.decay)
	if g.t > g.release_at { // pull the grid back so decay starts on time
		g.t = g.release_at
	}
}

func (g *hz_touch_gen) ramp_p(t float64) float64 {
	u := t / g.pl.ramp
	return g.pl.peak * (1 + g.pl.over) * hz_smoothstep(u)
}

// eval returns pressure and major at time t and advances jitter and drift.
func (g *hz_touch_gen) eval(t float64) (pressure float64, major float64) {
	pl := g.pl
	switch {
	case t < pl.ramp:
		pressure = g.ramp_p(t)
	case t <= g.release_at:
		g.jit = hz_clamp(0.75*g.jit+0.6*g.r.norm(), -1, 1)
		relax := pl.over * math.Exp(-(t-pl.ramp)/g.p.OverRelaxMs)
		pressure = pl.peak * (1 + relax + pl.jit_amp*g.jit)
		g.hold_p = pressure
		for !g.no_drift && g.drift_t+g.p.DriftEveryMs <= t {
			g.drift_t += g.p.DriftEveryMs
			g.dx = hz_clamp(g.dx+g.p.DriftStepPx*g.r.norm(), -g.p.DriftLimitPx, g.p.DriftLimitPx)
			g.dy = hz_clamp(g.dy+g.p.DriftStepPx*g.r.norm(), -g.p.DriftLimitPx, g.p.DriftLimitPx)
		}
	default:
		if !g.decay_set {
			g.decay_set = true
			if g.release_at < pl.ramp {
				g.decay_from = g.ramp_p(g.release_at)
			} else {
				g.decay_from = g.hold_p
			}
		}
		u := hz_clamp((t-g.release_at)/pl.decay, 0, 1)
		pressure = g.decay_from * math.Pow(1-u, 1.5)
	}
	if pressure > g.p.PressureMax {
		pressure = g.p.PressureMax
	}
	frac := hz_clamp(pressure/(pl.peak*(1+pl.over)), 0, 1)
	major = pl.major0 * (0.9 + 0.1*frac)
	return
}

func (g *hz_touch_gen) quant(pressure, major float64) (int32, int32) {
	q := int32(math.Round(pressure))
	if q < 1 {
		q = 1
	}
	m := int32(math.Round(major))
	if m < 1 {
		m = 1
	}
	return q, m
}

// next returns the next sample. at is its time in ms since touch down.
func (g *hz_touch_gen) next() (s hz_sample, done bool) {
	if g.done {
		return hz_sample{}, true
	}
	end := g.release_at + g.pl.decay
	if g.started && g.t >= end {
		g.done = true
		return hz_sample{at: end, kind: TouchActionRelease, dx: g.dx, dy: g.dy}, false
	}
	pr, mj := g.eval(g.t)
	if floor := 0.08 * g.pl.peak; pr < floor && g.t < g.release_at {
		pr = floor
	}
	q, m := g.quant(pr, mj)
	s = hz_sample{at: g.t, kind: TouchActionMove, dx: g.dx, dy: g.dy, major: m, pressure: q}
	if !g.started {
		g.started = true
		s.kind = TouchActionRequire
	}
	g.t += g.p.TickMs * (1 + g.p.TickJit*(2*g.r.f64()-1))
	if !math.IsInf(g.release_at, 1) && g.t > end {
		g.t = end
	}
	return s, false
}

// hz_slot_attrs gives touches that do not come from the humanizer (camera
// look, WASD wheel) a per-touch size and pressure with slow variation, so the
// bulk of the stream is not one constant value. Pass-through only: no ramps.
type hz_slot_attrs struct {
	mu sync.Mutex
	r  *hz_rng
	p  hz_params
	s  [16]struct{ major0, peak, j float64 }
}

func hz_new_slot_attrs(seed uint64, p hz_params) *hz_slot_attrs {
	return &hz_slot_attrs{r: hz_new_rng(seed ^ 0x5bd1e995), p: p}
}

func (a *hz_slot_attrs) value(id int32, fresh bool) (major, pressure int32) {
	if id < 0 || int(id) >= len(a.s) {
		return 4, int32(a.p.PressureMax)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	st := &a.s[id]
	if fresh {
		st.major0 = hz_trunc(a.p.MajorMin, a.p.MajorMax, func() float64 { return a.p.MajorMu + a.p.MajorSd*a.r.norm() })
		st.peak = hz_trunc(a.p.PeakMin, a.p.PeakMax, func() float64 { return a.p.PeakFromMajor*st.major0 + a.p.PeakSd*a.r.norm() })
		st.j = 0
	}
	st.j = hz_clamp(0.95*st.j+0.25*a.r.norm(), -1, 1)
	pr := hz_clamp(st.peak*(1+0.06*st.j), 1, a.p.PressureMax)
	mj := hz_clamp(st.major0*(1+0.03*st.j), 1, 255)
	return int32(math.Round(mj)), int32(math.Round(pr))
}

// hz_attrs is set by the handler when the humanizer is enabled.
var hz_attrs atomic.Pointer[hz_slot_attrs]

// hz_profile returns the parameter set for a named profile. "competitive"
// keeps variance in size, pressure and path but trims everything that costs
// latency: shorter taps, tighter stagger, no fatigue, no overshoot.
func hz_profile(name string) hz_params {
	p := hz_default_params()
	if name == "competitive" {
		p.TapMu, p.TapSigma, p.TapMinMs, p.TapMaxMs = 4.3, 0.30, 30, 250 // median ~74 ms
		p.StaggerMin, p.StaggerMax = 4, 10
		p.FatiguePerQuarterHour = 0
		p.MisclickP = 0
		p.OvershootMin, p.OvershootMax = 0, 0
		p.DragDwellMin, p.DragDwellMax = 4, 10
		p.DragEndHoldMin, p.DragEndHoldMax = 0, 6
		p.ReturnMin, p.ReturnMax = 20, 40
		p.MinContactMs = 30
	}
	return p
}
