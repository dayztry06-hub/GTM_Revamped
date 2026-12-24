package main

import "math"

// hz_micro_params describes how a real finger moves while it rests on a button: not at all for the first
// 50 to 100 ms after the landing, then now and then a small smooth slide of a pixel or two that comes
// back toward the landing, the way a thumb settles and shifts. Fitted to 748 taps and holds of the circle
// and in game captures (see tools/hz_micro_fit.md): the share of touches that have not moved after
// 0.1, 0.2, 0.4, 0.8 s is 76, 51, 36, 9 percent, the median distance from the landing is 2 px at 0.4 s,
// 5 px at 0.8 s, 9 px at 3 s.
type hz_micro_params struct {
	Rate               float64 // slides per second once the dwell is over
	Med, Sd            float64 // size of a slide: median in px and sd of its log
	DurMin, DurMax     float64 // ms a slide takes
	Revert             float64 // share of the distance from the landing a slide gives back
	Bound              float64 // px, the touch never gets further from the landing than this
	DwellMin, DwellMax float64 // ms the touch stays exactly where it landed
	Act                float64 // sd of the log of how active this touch is (some hold perfectly still, some keep moving)
	Aspect             float64 // size of the slides along y relative to x
	Still              float64 // share of touches that are planted: they slide StillRate times as often
	StillRate          float64
	// the lift: while the last frames fall the thumb shifts a few px (15% of taps, 35..70% of holds), mostly in
	// the final 1..3 frames. LiftP share of touches, LiftMed px and LiftSd log sd of the size, LiftMax the cap.
	LiftP, LiftMed, LiftSd, LiftMax float64
	// LiftHold is the extra share of touches that shift when they were held for a second or more (it grows
	// linearly with the hold time up to 1 s): real holds shift in 35 to 68% of the cases, taps in 15%.
	LiftHold float64
}

// hz_micro_tuned is the fit of the taps and holds of the real captures, found by a hill climb over the
// simulator (hz_micro_sim_test.go); loss 431 for the first guess, about 115 here (frame step sizes and the lift shift are part of the loss).
var hz_micro_tuned = hz_micro_params{
	Rate: 3.459, Med: 3.451, Sd: 1.346, DurMin: 96.04, DurMax: 132.9, Revert: 0.0929, Bound: 40,
	DwellMin: 20.28, DwellMax: 227.2, Act: 0.08694, Aspect: 0.7577, Still: 0.324, StillRate: 0.2445,
	LiftP: 0.1778, LiftMed: 2.652, LiftSd: 0.9129, LiftMax: 13.03, LiftHold: 0.45,
}

// hz_micro is the slide generator of one touch.
type hz_micro struct {
	r       *hz_rng
	p       hz_micro_params
	k       float64 // DRIFT_SCALE of the class
	slow    float64 // 1, or StillRate for a planted thumb
	act     float64
	next    float64 // start of the next slide, ms since the landing
	t0, dur float64 // the slide under way
	x0, y0  float64 // where it started
	x1, y1  float64 // where it ends
	have    bool
	cx, cy  float64
	last_t  float64
}

func hz_new_micro(r *hz_rng, p hz_micro_params, k float64) *hz_micro {
	m := &hz_micro{r: r, p: p, k: k}
	m.act = math.Exp(p.Act * r.norm())
	m.next = r.uni(p.DwellMin, p.DwellMax)
	m.slow = 1
	if r.f64() < p.Still {
		m.slow = math.Max(p.StillRate, 1e-3)
		m.next += math.Min(-math.Log(1-r.f64())/(p.Rate*0.001*m.slow), 1000) // planted, not frozen: it moves within a second
	}
	return m
}

// at returns the offset in px from the landing at t ms after it. t must not go back.
func (m *hz_micro) at(t float64) (float64, float64) {
	if m.p.Rate <= 0 || m.k <= 0 {
		return 0, 0
	}
	for m.next <= t {
		// the previous slide is over: commit it and plan the next
		if m.have {
			m.cx, m.cy = m.x1, m.y1
		}
		size := m.k * m.act * m.p.Med * math.Exp(m.p.Sd*m.r.norm())
		ang := m.r.uni(0, 2*math.Pi)
		dx, dy := size*math.Cos(ang), size*math.Sin(ang)*m.p.Aspect
		tx := m.cx + dx - m.p.Revert*m.cx
		ty := m.cy + dy - m.p.Revert*m.cy
		if d := math.Hypot(tx, ty); d > m.p.Bound*m.k {
			tx, ty = tx*m.p.Bound*m.k/d, ty*m.p.Bound*m.k/d
		}
		m.t0, m.dur = m.next, m.r.uni(m.p.DurMin, m.p.DurMax)
		m.x0, m.y0, m.x1, m.y1, m.have = m.cx, m.cy, tx, ty, true
		gap := -math.Log(1-m.r.f64()) / (m.p.Rate * 0.001 * math.Max(0.2, m.act))
		m.next = m.t0 + m.dur + gap
	}
	if !m.have {
		return 0, 0
	}
	s := (t - m.t0) / m.dur
	if s >= 1 {
		return m.x1, m.y1
	}
	if s < 0 {
		return m.cx, m.cy
	}
	e := s * s * s * (10 - 15*s + 6*s*s) // minimum jerk
	return m.x0 + (m.x1-m.x0)*e, m.y0 + (m.y1-m.y0)*e
}

// hz_lift is the small shift of a real thumb while it lifts. It plans one shift per touch: where in the four
// falling frames it happens (mostly the last ones), and how far and which way.
type hz_lift struct {
	on     bool
	frame  int // 0..hz_down_frames, index of the falling frame it happens in
	dx, dy float64
	done   bool
}

func hz_plan_lift(r *hz_rng, p hz_micro_params, k, held_ms float64) hz_lift {
	l := hz_lift{}
	pl := p.LiftP + p.LiftHold*math.Min(1, held_ms/1000)
	if pl <= 0 || k <= 0 || r.f64() >= pl {
		return l
	}
	size := math.Min(p.LiftMax, p.LiftMed*math.Exp(p.LiftSd*r.norm())) * k
	ang := r.uni(0, 2*math.Pi)
	l.on = true
	l.dx, l.dy = size*math.Cos(ang), size*math.Sin(ang)*p.Aspect
	// the shift lands in the last frames more often than in the first ones: 4:3:2:1 from the end
	u := r.f64()
	switch {
	case u < 0.4:
		l.frame = hz_down_frames
	case u < 0.7:
		l.frame = hz_down_frames - 1
	case u < 0.9:
		l.frame = hz_down_frames - 2
	default:
		l.frame = hz_down_frames - 3
	}
	return l
}
