package main

import (
	"math"
	"math/rand"
	"time"
)

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// hz_wheel_motion is the WASD wheel timing of one humanizer configuration:
// the spring pairs for the held direction (k, c) and for the return to the
// centre (rk, rc), and the release grace window.
type hz_wheel_motion struct {
	k, c, rk, rc           float64
	gmin, gmean, gmax, gsd float64
	tau, tau2, mix         float64
	frame_hz               float64
	dwell                  float64
	glide, fall            bool
	sub                    bool    // report fractional pixels (a real thumb uses every raw value of the panel)
	spread, carry, reach   float64 // landing spread scale, lift carry scale, upward only sprint reach jitter (sd, share)
	path, lean             float64 // thumb path (aim error, curved moves) scale, extra lean of upward pushes in degrees
}

func hz_new_wheel_motion(p hz_params) hz_wheel_motion {
	m := hz_wheel_motion{gmin: p.GraceMin, gmean: p.GraceMean, gmax: p.GraceMax, gsd: p.GraceSd, tau: p.WheelRiseTauMs, tau2: p.WheelTailMs, mix: p.WheelTailMix, frame_hz: p.WheelFrameHz, dwell: p.WheelLandDwell, glide: p.ReleaseGlide, fall: p.ReleaseFall, sub: p.WheelSubpx, spread: p.WheelLandSpread, carry: p.ReleaseCarry, reach: p.WheelReachJitter, path: p.WheelPathScale, lean: p.WheelPathLean}
	m.k, m.c = wheel_spring_for(p.WheelSettleMs)
	m.rk, m.rc = wheel_spring_for(p.WheelReturnMs)
	return m
}

func (m *hz_wheel_motion) grace_on() bool { return m.gmax > 0 }

// hz_land_dwell_ms are the deciles (0..100%) of the time a real thumb stayed on the exact
// landing pixel before it moved 8 px, 109 stick touches of a 300 s capture in the game. Most
// of them sit on 83 ms (ten frames of the panel); the panel holds a new touch still.
var hz_land_dwell_ms = [11]float64{17, 50, 58, 66, 83, 83.3, 83.3, 83.5, 83.5, 92, 233}

// sample_dwell draws how long a new stick touch stays on its landing point.
func (m *hz_wheel_motion) sample_dwell() time.Duration {
	if m.dwell <= 0 {
		return 0
	}
	u := rand.Float64() * 10
	i := int(u)
	if i > 9 {
		i = 9
	}
	f := u - float64(i)
	v := hz_land_dwell_ms[i] + (hz_land_dwell_ms[i+1]-hz_land_dwell_ms[i])*f
	return time.Duration(v * m.dwell * float64(time.Millisecond))
}

// sample_grace draws one grace length, truncated normal in ms.
func (m *hz_wheel_motion) sample_grace() time.Duration {
	for i := 0; i < 20; i++ {
		v := m.gmean + m.gsd*rand.NormFloat64()
		if v >= m.gmin && v <= m.gmax {
			return time.Duration(v * float64(time.Millisecond))
		}
	}
	return time.Duration(math.Max(m.gmin, math.Min(m.gmax, m.gmean)) * float64(time.Millisecond))
}

// wheel_grace is the state of one release grace: it runs from the moment the
// last direction key went up until a key comes back or the time is out.
type wheel_grace struct {
	on    bool
	since time.Time
	dur   time.Duration
}

const (
	gate_hold  = iota // a direction is held
	gate_glide        // no direction held, the touch stays down and returns to the centre
	gate_lift         // no direction held and nothing to wait for: release now
)

type gate_result struct {
	state     int
	started   bool // a grace began on this call
	cancelled bool // a key came back and ended a running grace
}

// step is the whole release decision of the WASD wheel for one tick. zero is
// "no direction key held", down is "the wheel touch is on the screen", enabled
// is "the grace may run" (humanizer on, grace configured, thumb chain on).
func (g *wheel_grace) step(now time.Time, zero, down, enabled bool, m *hz_wheel_motion) gate_result {
	if !zero {
		was := g.on
		g.on = false
		return gate_result{state: gate_hold, cancelled: was}
	}
	if !enabled || !down {
		g.on = false
		return gate_result{state: gate_lift}
	}
	started := false
	if !g.on {
		g.on, g.since, g.dur = true, now, m.sample_grace()
		started = true
	}
	if now.Sub(g.since) >= g.dur {
		g.on = false
		return gate_result{state: gate_lift, started: started}
	}
	return gate_result{state: gate_glide, started: started}
}

// hz_land_q are quantiles (share, px) of where a real thumb landed along the direction it pushed
// next (91 stick touches of the 300 s in game capture with a push of 150 px or more): p10 -49,
// p25 -23, p50 40, p75 84, p90 229. The two end points are assumed, not measured.
var hz_land_q = [][2]float64{{0, -90}, {0.1, -49}, {0.25, -23}, {0.5, 40}, {0.75, 84}, {0.9, 229}, {1, 300}}

const (
	hz_land_perp_mean = -16.0 // landing across the push direction: median -16 px, sd 65 px (same capture)
	hz_land_perp_sd   = 65.0
	hz_land_max       = 300.0 // px, bound of the unscaled landing distance
)

func hz_quantile(q [][2]float64, u float64) float64 {
	for i := 1; i < len(q); i++ {
		if u <= q[i][0] {
			t := (u - q[i-1][0]) / (q[i][0] - q[i-1][0])
			return q[i-1][1] + (q[i][1]-q[i-1][1])*t
		}
	}
	return q[len(q)-1][1]
}

// land_offset draws where a new stick touch lands relative to the stick centre, in px. dir is the
// unit direction of the held target. spread scales the real distribution; the bound scales too, so
// a small spread keeps the landing small. ok is false when there is no direction or no spread.
func (m *hz_wheel_motion) land_offset(dirx, diry float64) (dx, dy float64, ok bool) {
	if m.spread <= 0 || (dirx == 0 && diry == 0) {
		return 0, 0, false
	}
	l := math.Hypot(dirx, diry)
	dirx, diry = dirx/l, diry/l
	along := hz_quantile(hz_land_q, rand.Float64()) * m.spread
	perp := (hz_land_perp_mean + hz_land_perp_sd*math.Max(-2.5, math.Min(2.5, rand.NormFloat64()))) * m.spread
	dx, dy = along*dirx-perp*diry, along*diry+perp*dirx
	if r := math.Hypot(dx, dy); r > hz_land_max*m.spread {
		dx, dy = dx*hz_land_max*m.spread/r, dy*hz_land_max*m.spread/r
	}
	return dx, dy, true
}

// reach_scale draws the reach factor of one sprint push: 1 or a little more, never less, so the
// push still crosses the sprint ring and the screen edge stays far (the centre is 430 px from it).
func (m *hz_wheel_motion) reach_scale() float64 {
	if m.reach <= 0 {
		return 1
	}
	return 1 + math.Min(2*m.reach, math.Abs(m.reach*rand.NormFloat64()))
}

// hz_subpx adds the fractions a panel reports: where inside its pixel this touch sits (a real thumb
// has no pixel grid), a slow wander of the held position, and the panel's own report filter, which
// repeats the last position until the finger has moved a little (a real thumb holding still for 200 ms:
// sd 0.36 px per axis, 58% of the frames with no change at all, the rest 0.1..0.2 px).
type hz_subpx struct {
	sx, sy float64 // place inside the pixel, fixed per touch
	ox, oy float64 // wander (AR(1) per frame)
	ex, ey float64 // the position as reported: it changes only after it moved by hz_sub_hyst
}

const (
	hz_sub_sd   = 0.6   // px, per axis (slow wander; the report filter below cuts what the panel would not show)
	hz_sub_rho  = 0.985 // per 8.33 ms frame, the lag 1 autocorrelation of the real holds
	hz_sub_hyst = 0.15  // px
)

func (s *hz_subpx) land() {
	s.sx, s.sy = rand.Float64()-0.5, rand.Float64()-0.5
	s.ox, s.oy = 0, 0
}

// apply returns the position to report for a frame at (fx, fy). A touch that has just landed stays
// on its exact point (still), like the panel does.
func (s *hz_subpx) apply(fx, fy float64, still bool) (float64, float64) {
	if still {
		s.ex, s.ey = fx+s.sx, fy+s.sy
		return s.ex, s.ey
	}
	k := hz_sub_sd * math.Sqrt(1-hz_sub_rho*hz_sub_rho)
	s.ox = hz_sub_rho*s.ox + k*rand.NormFloat64()
	s.oy = hz_sub_rho*s.oy + k*rand.NormFloat64()
	if x := fx + s.sx + s.ox; math.Abs(x-s.ex) > hz_sub_hyst {
		s.ex = x
	}
	if y := fy + s.sy + s.oy; math.Abs(y-s.ey) > hz_sub_hyst {
		s.ey = y
	}
	return s.ex, s.ey
}

// hz_lift_frames is how many panel frames the end of a touch lasts: the thumb still moves while it
// leaves, the last hz_down_frames of them carry the falling TOUCH_MAJOR.
const hz_lift_frames = 7

// hz_lift_carry draws how far the thumb travels while it leaves the glass. Real lifts: 9 px
// in the last 60 ms (p10 1.8, p90 44), any direction. Capped at 30 px so the push direction
// the game reads does not turn by more than 7 degrees at the walk ring.
func hz_lift_carry(scale float64) (dx, dy float64) {
	if scale <= 0 {
		return 0, 0
	}
	m := math.Min(math.Exp(2.19+1.25*rand.NormFloat64()), 30) * scale
	a := rand.Float64() * 2 * math.Pi
	return m * math.Cos(a), m * math.Sin(a)
}

func hz_ease(u float64) float64 { return u * u * (3 - 2*u) }
