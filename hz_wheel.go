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
}

func hz_new_wheel_motion(p hz_params) hz_wheel_motion {
	m := hz_wheel_motion{gmin: p.GraceMin, gmean: p.GraceMean, gmax: p.GraceMax, gsd: p.GraceSd, tau: p.WheelRiseTauMs, tau2: p.WheelTailMs, mix: p.WheelTailMix, frame_hz: p.WheelFrameHz, dwell: p.WheelLandDwell, glide: p.ReleaseGlide, fall: p.ReleaseFall}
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
