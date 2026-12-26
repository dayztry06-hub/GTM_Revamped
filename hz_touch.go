package main

import (
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// hz_range is a window for a TOUCH_MAJOR level in raw axis units.
type hz_range struct{ Min, Max, Mean float64 }

// All humanizer tunables live here. Contact statistics come from real finger
// captures (touch_profile.json), see hz_load_profile. Values marked
// UNCALIBRATED are my defaults, not measurements.
type hz_params struct {
	// A: tap length, truncated normal in ms
	TapMean, TapSd float64
	TapMin, TapMax float64
	// the long taps: real taps are right skewed (p90 124 ms, p95 200 ms), a share TapTailP of them is drawn
	// from a lognormal with median TapTailMed, log sd TapTailSd, never longer than TapTailMax
	TapTailP, TapTailMed, TapTailSd, TapTailMax float64
	// touch signature, from real_touches.log (NVT panel, 120 Hz): pressure is a
	// fixed 1 while down (written by the uinput backend); TOUCH_MAJOR is sent
	// every frame, never repeats, moves by +-1 in ~85% of frames, rises to the
	// level in 2 frames and falls in 4. See hz_touch_gen.
	MajorAxisMax    float64 // declared ABS_MT_TOUCH_MAJOR max
	MajorRevert     float64 // pull of the zigzag back to the level, per raw unit of distance
	MajorWanderSd   float64 // raw units, sd of the slow level wander of long holds
	MajorWanderTau  float64 // ms, correlation time of that wander
	TickMs, TickJit float64 // frame period of the panel and its relative jitter
	MinContactMs    float64 // shortest contact of a released hold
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
	// WASD wheel motion (UNCALIBRATED until a joystick capture is analysed):
	// time to 98.5% of the held distance, time back to the centre when no key is
	// held, and the release grace: how long a wheel touch stays down after the
	// last direction key went up, so a strafe flip keeps the same finger down.
	// GraceMax 0 turns the grace off.
	WheelSettleMs, WheelReturnMs           float64
	GraceMin, GraceMean, GraceMax, GraceSd float64
	// WheelRiseTauMs is the first order lag of the stick (0 = off, the spring alone);
	// ReleaseGlide: during the grace the thumb returns to the centre (true) or stays at
	// the held position until it lifts or the next direction starts (false, like a real thumb).
	WheelRiseTauMs float64
	// WheelTailMs and WheelTailMix: the slow second lag blended into the rise (mix 0 = off).
	// WheelFrameHz: the held stick contact reports at this rate, a frame every 1/Hz s even when
	// nothing moved, like a panel scan (0 = send only when the position changes, every 4 ms tick).
	WheelTailMs, WheelTailMix, WheelFrameHz float64
	// WheelLandDwell scales the time a new stick touch stays exactly where it landed before it
	// moves (0 = off, 1 = the measured real distribution, median 83 ms). ReleaseFall: the last
	// frames before a stick touch lifts carry the falling TOUCH_MAJOR of a real thumb.
	WheelLandDwell float64
	ReleaseGlide   bool
	ReleaseFall    bool
	// WheelSubpx reports fractional pixels (a real thumb uses every raw value, the whole pixel
	// positions of the stock mapper are a clear mark). WheelLandSpread scales the real landing
	// distribution (0 = land on the centre like before), ReleaseCarry the motion of the thumb while
	// it leaves (0 = off), WheelReachJitter the upward only sd of the sprint reach (0 = off).
	WheelSubpx       bool
	WheelLandSpread  float64
	ReleaseCarry     float64
	WheelReachJitter float64
	// WheelPathScale scales the aim error and the curved moves of the stick (hz_path.go; 0 = straight
	// lines between the eight directions, 1 = measured on a real thumb). WheelPathLean leans upward
	// pushes to the left by that many degrees (the real thumb leans 10).
	WheelPathScale, WheelPathLean float64
	// Land is where a thumb touches down on a button (hz_land.go; Scale 0 = the legacy uniform +-10 px).
	Land hz_land_params
	// Scroll is the thumb swipe on a scrolling list, driven by wheel notches (hz_scroll.go).
	Scroll hz_scroll_params
}

// hz_competitive_classes are the drift budgets: slow, mean-reverting, hard
// bounded, everything low-passed at or below 5 Hz. Wheel position comes from
// the thumb chain in humanize.go, so that class only carries its peak window.
func hz_competitive_classes() (click, press, wheel, drag hz_class) {
	// Level = the value a contact's TOUCH_MAJOR zigzags around. Measured from
	// real_touches.log per contact (mean of the frames between the rise and the
	// fall): taps 9.5 sd 2.5 (n 124), 150..500 ms holds 8.8 sd 2.6 (n 20), holds
	// over 500 ms 10.3 sd 2.9 (n 37). Windows are the observed p5 and p95.
	click = hz_class{DriftBound: 1.0, DriftTheta: 0.4, DriftSigma: 0.3, DriftStepMin: 300, DriftStepMax: 800, DriftCutHz: 4,
		Level: hz_range{3.5, 16.5, 9.5}, LevelSd: 2.5, Scale: 1, Micro: hz_micro_tuned}
	press = hz_class{DriftBound: 0.5, DriftTheta: 0.4, DriftSigma: 0.2, DriftStepMin: 500, DriftStepMax: 1000, DriftCutHz: 3,
		Level: hz_range{2.8, 12.5, 8.8}, LevelSd: 2.6, Scale: 1, Micro: hz_micro_tuned}
	wheel = hz_class{Level: hz_range{4.5, 20.5, 11.9}, LevelSd: 2.9, Scale: 1}
	// the level and wander of a swipe come from the 212 camera contacts of the in game capture (hill climb in
	// /tmp/hc/press_fit.py, see the commit message): the level moves by several units inside one contact.
	drag = hz_class{DriftBound: 0.5, DriftTheta: 0.4, DriftSigma: 0.2, DriftStepMin: 100, DriftStepMax: 250, DriftCutHz: 3,
		Level: hz_range{4.5, 20.5, 10.1}, LevelSd: 1.92, Scale: 1,
		WanderSd: 2.634, WanderTau: 531.4, WanderVar: 1.108, Revert: 0.1137}
	return
}

// hz_default_params is the "full" profile: the competitive drift budgets x1.5.
func hz_default_params() hz_params {
	c, p, w, d := hz_competitive_classes()
	return hz_params{
		TapMean: 85, TapSd: 15, TapMin: 50, TapMax: 150, TapTailP: 0.10, TapTailMed: 190, TapTailSd: 0.4, TapTailMax: 320,
		MajorAxisMax: 255, // declared ABS_MT_TOUCH_MAJOR max
		MajorRevert:  0.2, MajorWanderSd: 1.2, MajorWanderTau: 2000,
		TickMs: 1000.0 / 120, TickJit: 0.02, // the panel reports every 8.33 ms, 8.0..8.6 in the log
		MinContactMs: 50,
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
		WheelSettleMs: wheel_settle_ms, WheelReturnMs: wheel_return_ms, WheelRiseTauMs: wheel_rise_tau_ms, WheelTailMs: wheel_tail_tau_ms, WheelTailMix: wheel_tail_mix, WheelFrameHz: wheel_frame_hz, WheelLandDwell: 1, ReleaseFall: true, WheelSubpx: true, WheelLandSpread: 0.35, ReleaseCarry: 1, WheelReachJitter: 0.05, WheelPathScale: 1, WheelPathLean: 2, Land: hz_land_defaults(), Scroll: hz_scroll_defaults(),
		GraceMin: 90, GraceMean: 170, GraceMax: 400, GraceSd: 55,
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
	level   float64    // value TOUCH_MAJOR zigzags around
	contact float64    // total contact ms for a tap, <=0 for an open ended hold
	up      [2]float64 // first two frames as a share of the level
	down    [hz_down_frames]float64
}

// hz_down_frames: after the last hold frame the log shows 4 falling frames
// (about 33 ms) and then the release frame, which carries TOUCH_MAJOR 0.
const hz_down_frames = 4

// hz_sample_plan draws a plan for a touch of class cls. fixed_ms>0 pins the
// contact length (configured auto fire timings); 0 draws it from the real tap
// distribution scaled by fatigue; <0 makes it open ended.
func hz_sample_plan(r *hz_rng, p *hz_params, cls hz_class, fatigue, fixed_ms float64) hz_touch_plan {
	pl := hz_touch_plan{}
	lv := cls.Level
	pl.level = hz_trunc(lv.Min, lv.Max, func() float64 { return lv.Mean + cls.LevelSd*r.norm() })
	// shares of the level in the first two frames and the four falling ones, mean and sd
	// measured over the taps of real_touches.log (rise 0.65/0.93, fall 0.91 0.71 0.38 0.51)
	pl.up = [2]float64{hz_clamp(0.65+0.23*r.norm(), 0.25, 1.1), hz_clamp(0.93+0.12*r.norm(), 0.55, 1.15)}
	pl.down = [hz_down_frames]float64{
		hz_clamp(0.91+0.16*r.norm(), 0.5, 1.1), hz_clamp(0.71+0.21*r.norm(), 0.25, 1), hz_clamp(0.38+0.21*r.norm(), 0.1, 0.8), hz_clamp(0.5+0.35*r.norm(), 0.1, 1.2),
	}
	switch {
	case fixed_ms > 0:
		pl.contact = fixed_ms
	case fixed_ms == 0:
		if p.TapTailP > 0 && r.f64() < p.TapTailP {
			pl.contact = hz_trunc(p.TapMax, p.TapTailMax, func() float64 { return p.TapTailMed * fatigue * math.Exp(p.TapTailSd*r.norm()) })
		} else {
			pl.contact = hz_trunc(p.TapMin, p.TapMax, func() float64 { return p.TapMean*fatigue + p.TapSd*r.norm() })
		}
	default:
		pl.contact = -1
	}
	return pl
}

type hz_sample struct {
	at     float64 // ms since touch down
	kind   int8    // TouchActionRequire / TouchActionMove / TouchActionRelease
	dx, dy float64 // px offset from the touch's base position
	major  int32   // TOUCH_MAJOR raw units
}

// hz_touch_gen is the per-touch TOUCH_MAJOR and position generator. Time is
// cut into panel frames. Frame 0 and 1 rise to the level, the hold frames
// zigzag around it (never the same value twice in a row, +-1 in about 85% of
// frames, a few 2 and 3 steps, falls a little larger than rises), 4 frames
// fall, and the release frame carries 0. This is the shape of every contact
// in real_touches.log. It is pure: it only needs the times it is asked about,
// so tests drive it with a virtual clock and the runtime with real sleeps.
type hz_touch_gen struct {
	wander_k  int
	p         *hz_params
	pl        hz_touch_plan
	r         *hz_rng
	dn        *hz_drift2
	mi        *hz_micro
	lift      hz_lift
	mp        hz_micro_params // planned lazily at the first falling frame: it needs the hold time
	mk        float64
	lr        *hz_rng
	lplanned  bool
	dx, dy    float64
	vals      []int32 // value of every frame generated so far
	fd        int     // first falling frame, <0 while an open ended hold has not been released
	off       float64 // slow level wander
	wsd, wtau float64 // its sd and correlation time
	rv        float64 // pull of the zigzag back to the level
	k         int     // next frame for next()
	done      bool
	started   bool
}

// hz_new_touch_gen builds the generator for one touch of gesture class cls.
// with_drift=false (drags) leaves position to the caller. Taps shorter than
// 150 ms get no position drift: every tap in the log is perfectly still.
func hz_new_touch_gen(r *hz_rng, p *hz_params, pl hz_touch_plan, cls hz_class, with_drift bool) *hz_touch_gen {
	g := &hz_touch_gen{p: p, pl: pl, r: r, fd: -1, wsd: p.MajorWanderSd, wtau: p.MajorWanderTau, rv: p.MajorRevert}
	if cls.Revert > 0 {
		g.rv = cls.Revert
	}
	if cls.WanderSd > 0 && cls.WanderTau > 0 {
		g.wsd, g.wtau = cls.WanderSd, cls.WanderTau
		if cls.WanderVar > 0 {
			g.wsd *= math.Exp(cls.WanderVar*r.norm() - cls.WanderVar*cls.WanderVar/2)
		}
		g.off = g.wsd * r.norm() // a swipe starts anywhere in the stationary spread of its level
	}
	if with_drift && cls.Micro.Rate > 0 {
		g.mi = hz_new_micro(r.fork(), cls.Micro, cls.sc())
		g.mp, g.mk, g.lr = cls.Micro, cls.sc(), r.fork()
	} else if with_drift && cls.DriftBound > 0 && (pl.contact <= 0 || pl.contact > 150) {
		g.dn = hz_new_drift2(r, cls)
	}
	if pl.contact > 0 {
		n := int(math.Round(pl.contact / p.TickMs)) // frame the release lands on
		g.fd = n - hz_down_frames
		if g.fd < 3 {
			g.fd = 3
		}
	}
	return g
}

// release_frame is the frame carrying the release, -1 while open ended.
func (g *hz_touch_gen) release_frame() int {
	if g.fd < 0 {
		return -1
	}
	return g.fd + hz_down_frames
}

// release_at is the start of the fall in ms, +Inf while open ended.
func (g *hz_touch_gen) release_at() float64 {
	if g.fd < 0 {
		return math.Inf(1)
	}
	return float64(g.fd) * g.p.TickMs
}

// set_release_at starts the fall at the first frame boundary at or after t ms.
func (g *hz_touch_gen) set_release_at(t float64) {
	f := int(math.Ceil(t/g.p.TickMs - 1e-9))
	if f < 3 {
		f = 3
	}
	if f < len(g.vals) { // frames already produced cannot fall
		f = len(g.vals)
	}
	g.fd = f
}

// request_release ends an open ended hold. now is ms since touch down.
func (g *hz_touch_gen) request_release(now float64) {
	if g.fd >= 0 {
		return
	}
	min_fd := int(math.Ceil(g.p.MinContactMs/g.p.TickMs)) - hz_down_frames
	f := int(math.Ceil(now / g.p.TickMs))
	if f < min_fd {
		f = min_fd
	}
	g.set_release_at(float64(f) * g.p.TickMs)
}

func (g *hz_touch_gen) step_mag(up bool) int32 {
	u := g.r.f64()
	if up {
		if u < 0.97 {
			return 1
		}
		return 2
	}
	switch {
	case u < 0.84:
		return 1
	case u < 0.97:
		return 2
	}
	return 3
}

// fill generates frames up to and including f.
func (g *hz_touch_gen) fill(f int) {
	pl := g.pl
	for len(g.vals) <= f {
		k := len(g.vals)
		var v float64
		last := int32(0)
		if k > 0 {
			last = g.vals[k-1]
		}
		switch {
		case k == 0:
			v = pl.up[0] * pl.level
		case k == 1:
			v = pl.up[1] * pl.level
		case g.fd >= 0 && k >= g.fd:
			v = pl.down[k-g.fd] * g.level_at(k)
			if !g.lplanned && g.lr != nil {
				g.lplanned = true
				g.lift = hz_plan_lift(g.lr, g.mp, g.mk, float64(g.fd)*g.p.TickMs)
			}
			if g.lift.on && !g.lift.done && k-g.fd >= g.lift.frame {
				g.dx, g.dy = g.dx+g.lift.dx, g.dy+g.lift.dy
				g.lift.done = true
			}
		default:
			// zigzag step towards the (slowly wandering) level
			lv := g.level_at(k)
			pu := hz_clamp(0.5+g.rv*(lv-float64(last)), 0.03, 0.97)
			if g.r.f64() < pu {
				v = float64(last + g.step_mag(true))
			} else {
				v = float64(last - g.step_mag(false))
			}
			if g.mi != nil {
				g.dx, g.dy = g.mi.at(float64(k) * g.p.TickMs)
			} else if g.dn != nil {
				g.dx, g.dy = g.dn.at(float64(k) * g.p.TickMs)
			}
		}
		n := int32(math.Round(v))
		if n < 1 {
			n = 1
		}
		if float64(n) > g.p.MajorAxisMax {
			n = int32(g.p.MajorAxisMax)
		}
		if n == last && k > 0 { // the driver never sends the same value twice in a row
			if g.r.f64() < 0.5 && n > 1 {
				n--
			} else {
				n++
			}
		}
		g.vals = append(g.vals, n)
	}
}

// level_at is the level plus the slow wander, advanced one frame per call at
// increasing k.
func (g *hz_touch_gen) level_at(k int) float64 {
	if k != g.wander_k {
		g.wander_k = k
		tau := g.wtau / g.p.TickMs
		g.off += -g.off/tau + g.wsd*math.Sqrt(2/tau)*g.r.norm()
	}
	return g.pl.level + g.off
}

// eval returns TOUCH_MAJOR at time t ms (the value of the frame t falls in).
func (g *hz_touch_gen) eval(t float64) float64 {
	f := int(t / g.p.TickMs)
	if f < 0 {
		f = 0
	}
	g.fill(f)
	return float64(g.vals[f])
}

// next returns the next sample. at is its time in ms since touch down.
func (g *hz_touch_gen) next() (s hz_sample, done bool) {
	if g.done {
		return hz_sample{}, true
	}
	k := g.k
	at := float64(k) * g.p.TickMs
	if rf := g.release_frame(); rf >= 0 && k >= rf {
		g.done = true
		if g.lift.on && !g.lift.done {
			g.dx, g.dy = g.dx+g.lift.dx, g.dy+g.lift.dy
			g.lift.done = true
		}
		return hz_sample{at: at, kind: TouchActionRelease, dx: g.dx, dy: g.dy}, false
	}
	g.fill(k)
	s = hz_sample{at: at + g.p.TickMs*g.p.TickJit*(2*g.r.f64()-1)*0.5, kind: TouchActionMove, dx: g.dx, dy: g.dy, major: g.vals[k]}
	if k == 0 {
		s.at = 0
		s.kind = TouchActionRequire
	}
	g.k++
	g.started = true
	return s, false
}

// hz_slot_attrs gives touches that do not come from the humanizer's own
// gestures (camera look, WASD wheel) the same TOUCH_MAJOR behaviour: value()
// returns the current frame of a generator started at touch down. Their value
// is only sent with their moves, there is no ramp down since the release is
// not announced.
type hz_slot_attrs struct {
	mu sync.Mutex
	r  *hz_rng
	p  hz_params
	s  [16]struct {
		g    *hz_touch_gen
		t0   time.Time
		last int32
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
	st.last = int32(math.Round(st.g.eval(float64(time.Since(st.t0)) / 1e6)))
	return st.last
}

// fall is the TOUCH_MAJOR of falling frame k (0..hz_down_frames-1) of a touch that is about to
// lift: the last level it had times the share this touch drew for that frame.
func (a *hz_slot_attrs) fall(id int32, k int) int32 {
	if id < 0 || int(id) >= len(a.s) || k < 0 || k >= hz_down_frames {
		return 1
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	st := &a.s[id]
	if st.g == nil || st.last <= 0 {
		return 1
	}
	v := int32(math.Round(float64(st.last) * st.g.pl.down[k]))
	if v < 1 {
		v = 1
	}
	return v
}

// hz_attrs is set by the handler when the humanizer is enabled.
var hz_attrs atomic.Pointer[hz_slot_attrs]
