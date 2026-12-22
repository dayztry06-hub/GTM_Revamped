package main

import "math"

type hz_pt struct{ x, y float64 }

func (a hz_pt) add(b hz_pt) hz_pt   { return hz_pt{a.x + b.x, a.y + b.y} }
func (a hz_pt) sub(b hz_pt) hz_pt   { return hz_pt{a.x - b.x, a.y - b.y} }
func (a hz_pt) mul(k float64) hz_pt { return hz_pt{a.x * k, a.y * k} }
func (a hz_pt) length() float64     { return math.Hypot(a.x, a.y) }
func (a hz_pt) unit() hz_pt {
	l := a.length()
	if l == 0 {
		return hz_pt{1, 0}
	}
	return hz_pt{a.x / l, a.y / l}
}

// hz_bezier evaluates a Bezier of any degree with de Casteljau.
func hz_bezier(ctrl []hz_pt, u float64) hz_pt {
	var tmp [8]hz_pt
	n := copy(tmp[:], ctrl)
	for k := n - 1; k > 0; k-- {
		for i := 0; i < k; i++ {
			tmp[i] = tmp[i].mul(1 - u).add(tmp[i+1].mul(u))
		}
	}
	return tmp[0]
}

const hz_lut_n = 48

type hz_leg struct {
	ctrl []hz_pt
	lut  [hz_lut_n + 1]float64 // cumulative arc length at u=i/n
}

type hz_path struct {
	legs  []hz_leg
	total float64
}

// hz_make_leg builds one leg a->b with k random interior control points. They
// sit at sorted random fractions along the chord and are pushed sideways by
// 3..12% of the chord length with random sign.
func hz_make_leg(r *hz_rng, p *hz_params, a, b hz_pt, k int) hz_leg {
	chord := b.sub(a)
	l := chord.length()
	dir := chord.unit()
	nrm := hz_pt{-dir.y, dir.x}
	fr := make([]float64, k)
	for i := range fr {
		fr[i] = r.uni(0.15, 0.85)
	}
	for i := 1; i < k; i++ { // insertion sort, k<=3
		for j := i; j > 0 && fr[j] < fr[j-1]; j-- {
			fr[j], fr[j-1] = fr[j-1], fr[j]
		}
	}
	ctrl := make([]hz_pt, 0, k+2)
	ctrl = append(ctrl, a)
	for i := 0; i < k; i++ {
		side := r.uni(p.DragSideMin, p.DragSideMax) * l
		if r.f64() < 0.5 {
			side = -side
		}
		along := fr[i] * l
		ctrl = append(ctrl, a.add(dir.mul(along)).add(nrm.mul(side)))
	}
	ctrl = append(ctrl, b)
	lg := hz_leg{ctrl: ctrl}
	prev := a
	for i := 1; i <= hz_lut_n; i++ {
		q := hz_bezier(ctrl, float64(i)/hz_lut_n)
		lg.lut[i] = lg.lut[i-1] + q.sub(prev).length()
		prev = q
	}
	return lg
}

func hz_make_path(r *hz_rng, p *hz_params, pts []hz_pt) *hz_path {
	pa := &hz_path{}
	for i := 0; i+1 < len(pts); i++ {
		k := p.DragBezierMin
		if p.DragBezierMax > p.DragBezierMin && r.f64() < 0.5 {
			k = p.DragBezierMax
		}
		lg := hz_make_leg(r, p, pts[i], pts[i+1], k)
		pa.total += lg.lut[hz_lut_n]
		pa.legs = append(pa.legs, lg)
	}
	return pa
}

// at returns the point at arc length s along the path and the unit tangent.
func (pa *hz_path) at(s float64) (hz_pt, hz_pt) {
	s = hz_clamp(s, 0, pa.total)
	for li := range pa.legs {
		lg := &pa.legs[li]
		ll := lg.lut[hz_lut_n]
		if s > ll && li < len(pa.legs)-1 {
			s -= ll
			continue
		}
		lo, hi := 0, hz_lut_n
		for hi-lo > 1 {
			mid := (lo + hi) / 2
			if lg.lut[mid] <= s {
				lo = mid
			} else {
				hi = mid
			}
		}
		span := lg.lut[hi] - lg.lut[lo]
		f := 0.0
		if span > 0 {
			f = (s - lg.lut[lo]) / span
		}
		u := (float64(lo) + f) / hz_lut_n
		pt := hz_bezier(lg.ctrl, u)
		const e = 1.0 / 256
		u0, u1 := math.Max(0, u-e), math.Min(1, u+e)
		tg := hz_bezier(lg.ctrl, u1).sub(hz_bezier(lg.ctrl, u0)).unit()
		return pt, tg
	}
	return hz_pt{}, hz_pt{1, 0}
}

// hz_s_pos is the travelled fraction at time fraction tau for a speed profile
// that rises as sin, peaks at m and falls as cos. Zero speed at both ends.
func hz_s_pos(tau, m float64) float64 {
	tau = hz_clamp(tau, 0, 1)
	if tau <= m {
		return m * (1 - math.Cos(math.Pi*tau/(2*m)))
	}
	return m + (1-m)*math.Sin(math.Pi*(tau-m)/(2*(1-m)))
}

// hz_s_vel is dS/dtau, peak pi/2.
func hz_s_vel(tau, m float64) float64 {
	tau = hz_clamp(tau, 0, 1)
	if tau <= m {
		return math.Pi / 2 * math.Sin(math.Pi*tau/(2*m))
	}
	return math.Pi / 2 * math.Cos(math.Pi*(tau-m)/(2*(1-m)))
}

// hz_gen_drag compiles a complete swipe into timed samples. pts has at least
// two points (start ... destination) in px. total_ms is the motion time the
// caller wants. Every sample's dx,dy is absolute (base position is 0,0).
func hz_gen_drag(r *hz_rng, p *hz_params, fatigue float64, pts []hz_pt, total_ms float64) []hz_sample {
	if len(pts) < 2 {
		return nil
	}
	pts = append([]hz_pt(nil), pts...)
	last := len(pts) - 1
	dest := pts[last]
	T := total_ms * math.Exp(0.06*r.norm())
	if T < 40 {
		T = 40
	}

	var chord float64
	for i := 0; i < last; i++ {
		chord += pts[i+1].sub(pts[i]).length()
	}
	fast := chord/T >= p.DragFastSpeed
	var over_pt hz_pt
	if fast {
		dir := pts[last].sub(pts[last-1]).unit()
		over_pt = dest.add(dir.mul(r.uni(p.OvershootMin, p.OvershootMax) * chord))
		pts[last] = over_pt
	}
	path := hz_make_path(r, p, pts)
	m := r.uni(p.DragPeakMin, p.DragPeakMax)

	pl := hz_sample_plan(r, p, fatigue, -1)
	g := hz_new_touch_gen(r, p, pl)
	g.no_drift = true
	dwell := r.uni(p.DragDwellMin, p.DragDwellMax)
	ret := 0.0
	if fast {
		ret = r.uni(p.ReturnMin, p.ReturnMax)
	}
	end_hold := r.uni(p.DragEndHoldMin, p.DragEndHoldMax)
	motion_end := dwell + T
	g.release_at = motion_end + ret + end_hold

	jit_amp := r.uni(p.DragJitMinPx, p.DragJitMaxPx)
	jit := 0.0
	var out []hz_sample
	emit := func(t float64, kind int8, pos hz_pt) {
		pr, mj := g.eval(t)
		if floor := 0.08 * pl.peak; pr < floor && t < g.release_at {
			pr = floor
		}
		q, mq := g.quant(pr, mj)
		out = append(out, hz_sample{at: t, kind: kind, dx: pos.x, dy: pos.y, major: mq, pressure: q})
	}

	// dwell: finger is down and pressure ramps, no motion yet
	emit(0, TouchActionRequire, pts[0])
	for t := p.TickMs; t < dwell-7; t += p.TickMs * (1 + p.TickJit*(2*r.f64()-1)) {
		emit(t, TouchActionMove, pts[0])
	}

	// motion
	t := dwell
	for t < motion_end {
		tau := (t - dwell) / T
		s := hz_s_pos(tau, m) * path.total
		pos, tg := path.at(s)
		jit = hz_clamp(0.8*jit+0.5*r.norm(), -1, 1)
		taper := math.Sin(math.Pi * hz_clamp(tau, 0, 1))
		off := jit * jit_amp * taper
		pos = pos.add(hz_pt{-tg.y, tg.x}.mul(off))
		emit(t, TouchActionMove, pos)
		speed := path.total * hz_s_vel(tau, m) / T // px/ms
		hz := p.DragHzMin + (p.DragHzMax-p.DragHzMin)*hz_clamp(speed/p.DragHzRefSpeed, 0, 1)
		t += 1000 / hz * (1 + 0.08*(2*r.f64()-1))
		if t > motion_end-7 { // a sample this close to the end would exceed the rate ceiling
			break
		}
	}
	end_pos := path.legs[len(path.legs)-1].ctrl[len(path.legs[len(path.legs)-1].ctrl)-1]
	emit(motion_end, TouchActionMove, end_pos)

	// return from the overshoot to the real destination
	if fast {
		for rt := p.TickMs * 1.5; rt < ret-7; rt += p.TickMs * 1.5 * (1 + p.TickJit*(2*r.f64()-1)) {
			u := rt / ret
			e := 1 - (1-u)*(1-u)
			emit(motion_end+rt, TouchActionMove, over_pt.mul(1-e).add(dest.mul(e)))
		}
		emit(motion_end+ret, TouchActionMove, dest)
	}

	// settle at the destination, then lift through the normal decay
	for ht := motion_end + ret + p.TickMs; ht < g.release_at-7; ht += p.TickMs * (1 + p.TickJit*(2*r.f64()-1)) {
		emit(ht, TouchActionMove, dest)
	}
	for dt := g.release_at; dt < g.release_at+pl.decay-7; dt += p.TickMs {
		emit(dt, TouchActionMove, dest)
	}
	out = append(out, hz_sample{at: g.release_at + pl.decay, kind: TouchActionRelease, dx: dest.x, dy: dest.y})
	return out
}
