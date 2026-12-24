package main

import (
	"fmt"
	"math"
	"math/rand"
)

// WASD wheel position chain: thumb_shape (what the held direction maps to) ->
// thumb_drift (slow offset, in handler.go) -> thumb_spring (finger inertia).
// All three centre on the held target, never on the stick centre.
const (
	shape_theta   = 0.004
	shape_r_sigma = 0.008 // px per tick of radial wander, stationary sd = sigma/sqrt(2*theta) = 0.09 px
	shape_r_mean  = 0.1   // px the held position sits short of the full target distance
	shape_r_limit = 0.25  // px, hard bound of that shortfall (the full target distance is the other bound)
	// Sideways wander of the held aim, in pixels and not in degrees. It used to
	// be an angle (sd 1 deg, bound 1.8 deg): at the 282 px sprint range that is
	// sd 4.9 px, bound 9 px, and DRIFT_SCALE did not touch it. Now it is the same
	// few pixels at every range and follows DRIFT_SCALE.WHEEL.
	shape_lat_sd    = 0.8 // px, stationary sd at DRIFT_SCALE 1
	shape_lat_limit = 2.0 // px, hard bound at DRIFT_SCALE 1
)

type thumb_shape struct {
	s, lat float64 // s: radial shortfall in px (>= 0), lat: sideways offset in px
	init   bool
}

// apply returns where the held aim sits. scale is DRIFT_SCALE.WHEEL: it scales
// the sideways wander and its bound (0 holds the exact line).
func (s *thumb_shape) apply(ix, iy, tx, ty int32, scale float64) (int32, int32) {
	if !s.init {
		s.s = shape_r_mean
		s.init = true
	}
	s.s += -shape_theta*(s.s-shape_r_mean) + shape_r_sigma*rand.NormFloat64()
	s.lat += -shape_theta*s.lat + scale*shape_lat_sd*math.Sqrt(2*shape_theta)*rand.NormFloat64()
	s.s = math.Max(0, math.Min(shape_r_limit, s.s))
	lim := shape_lat_limit * scale
	s.lat = math.Max(-lim, math.Min(lim, s.lat))
	dx, dy := float64(tx-ix), float64(ty-iy)
	l := math.Hypot(dx, dy)
	if l == 0 {
		return tx, ty
	}
	r := 1.0
	if l > 4 {
		r = 1 - s.s/l // the radial wander is a few pixels, not a share of the distance
	}
	nx := dx*r - dy/l*s.lat // (-dy, dx)/l is the unit vector across the aim
	ny := dy*r + dx/l*s.lat
	return ix + int32(math.Round(nx)), iy + int32(math.Round(ny))
}

const (
	spring_k     = 0.0016
	spring_c     = 0.045
	spring_noise = 0.015 // 0.12 in the stock build
	spring_limit = 0.25  // px, bound of the noise excursion once the target has settled
	spring_still = 150   // ticks (600 ms) the target must hold before that bound applies, so the lag after a move is untouched
)

type thumb_spring struct {
	k, c         float64 // stiffness and damping per tick, 0 means spring_k and spring_c (the stock, underdamped pair)
	x, y, vx, vy float64
	ax, ay       float64
	still        int
	init         bool
}

func (s *thumb_spring) reset() { s.init = false }

// seed starts the spring at the point where the touch landed. Without it the
// first follow adopts the first ramp step, up to 60 px away, and the first frame
// after a touch down jumps that far in 4 ms.
func (s *thumb_spring) seed(x, y int32) {
	if s.init {
		return
	}
	s.x, s.y, s.vx, s.vy = float64(x), float64(y), 0, 0
	s.ax, s.ay, s.still = float64(x), float64(y), 0
	s.init = true
}

// follow moves one tick towards the target. scale multiplies the noise and the
// bound (DRIFT_SCALE.WHEEL).
func (s *thumb_spring) follow(tx, ty int32, scale float64) (int32, int32) {
	if !s.init {
		s.x, s.y, s.vx, s.vy = float64(tx), float64(ty), 0, 0
		s.ax, s.ay, s.still = float64(tx), float64(ty), 0
		s.init = true
	}
	if math.Abs(float64(tx)-s.ax) > 5 || math.Abs(float64(ty)-s.ay) > 5 { // the target jumped (a step of the wheel ramp or a direction change)
		s.still = 0
	} else if s.still < spring_still {
		s.still++
	}
	s.ax, s.ay = float64(tx), float64(ty) // per tick comparison: slow wander of the target does not count as a jump
	k, c := s.k, s.c
	if k == 0 || c == 0 {
		k, c = spring_k, spring_c
	}
	s.vx += k*(float64(tx)-s.x) - c*s.vx + scale*spring_noise*rand.NormFloat64()
	s.vy += k*(float64(ty)-s.y) - c*s.vy + scale*spring_noise*rand.NormFloat64()
	s.x += s.vx
	s.y += s.vy
	if s.still >= spring_still {
		lim := spring_limit * scale
		s.x = math.Max(float64(tx)-lim, math.Min(float64(tx)+lim, s.x))
		s.y = math.Max(float64(ty)-lim, math.Min(float64(ty)+lim, s.y))
	}
	return int32(math.Round(s.x)), int32(math.Round(s.y))
}

// anchor_offset is the random landing offset of a touch down: normal, sd 6 px
// per axis, resampled until it lies inside a 15 px circle.
func anchor_offset() (int32, int32) {
	for {
		x, y := math.Round(6*rand.NormFloat64()), math.Round(6*rand.NormFloat64())
		if math.Hypot(x, y) <= 15 {
			return int32(x), int32(y)
		}
	}
}

const wheel_step_val = int32(60)

// The stock spring (k 0.0016, c 0.045 per tick) has damping ratio 0.56: it
// swings 13 px past a 180 px target and back to 2 px short of it before it
// settles. With the humanizer on the wheel uses a critically damped pair
// instead: no overshoot, no undershoot. wheel_spring_for turns "98.5% of the
// distance after ms" into that pair (4 ms ticks). Commit 6 used 400 ms, which
// felt slow; the defaults are UNCALIBRATED until a joystick capture is analysed.
const (
	wheel_settle_ms   = 30.0  // finger inertia after the rise lag: time to 98.5% of a step
	wheel_return_ms   = 30.0  // same, while the release grace returns to the centre
	wheel_rise_tau_ms = 30.0  // fast part of the stick rise, fitted with the tail below to the real sprint pushes
	wheel_tail_tau_ms = 110.0 // slow part of the rise
	wheel_tail_mix    = 0.6   // share of the output that follows the slow part
	wheel_frame_hz    = 120.0 // report rate of the held stick contact: measured 120.0 Hz in the game too (300 s of play, 99.9% of 18k gaps at 8.33 ms, display mode 120 Hz)
)

func wheel_spring_for(ms float64) (k, c float64) {
	w := 6.15 / (ms / 4.0) // 1-(1+wt)e^-wt = 0.985 at wt = 6.15
	return w * w, 2 * w
}

func update_wheel_xy(last_x, last_y, target_x, target_y int32) (int32, int32) {
	if last_x == target_x && last_y == target_y {
		return last_x, last_y
	} else {
		x_rest := target_x - last_x
		y_rest := target_y - last_y
		total_rest := int32(math.Sqrt(float64(x_rest*x_rest + y_rest*y_rest)))
		if total_rest <= wheel_step_val {
			return target_x, target_y
		} else {
			return last_x + x_rest*wheel_step_val/total_rest, last_y + y_rest*wheel_step_val/total_rest
		}
	}
}

// wheel_walker is the whole WASD wheel position path for one 4 ms tick:
// thumb_shape (where the thumb aims) -> update_wheel_xy (the 60 px ramp) ->
// thumb_drift -> thumb_spring (finger inertia). Nothing else moves a
// WASD-held touch when no pointer mapper is active.
type wheel_walker struct {
	shape  thumb_shape
	drift  thumb_drift
	spring thumb_spring
	path   hz_thumb_path // thumb aim error and curved moves (PATH_SCALE)
	px, py int32
	fx, fy float64 // the last position before the rounding
	have   bool
	// last tick, for the forensic log: the target after the shape, the drift offset
	st_x, st_y, dr_x, dr_y int32
	// first order rise stage in front of the spring: a real thumb leaves at once and
	// closes the distance with a long tail (about 80 ms time constant), not like a
	// spring that starts slowly
	alpha  float64
	tau    float64
	lx, ly float64
	lseed  bool
	// optional second, slower lag blended in: a real push leaves fast and then crawls the
	// last 10 percent, which one time constant cannot do
	alpha2   float64
	tau2     float64
	mix      float64
	l2x, l2y float64
	lseed2   bool
}

// set_tail adds the slow lag: share mix of the output follows a lag of tau2 ms (0 = off).
func (w *wheel_walker) set_tail(tau2, mix float64) {
	if tau2 == w.tau2 && mix == w.mix {
		return
	}
	w.tau2, w.mix = tau2, mix
	if tau2 <= 0 || mix <= 0 {
		w.alpha2, w.mix = 0, 0
		return
	}
	w.alpha2 = 1 - math.Exp(-4.0/tau2)
}

// set_tau sets the rise time constant in ms, 0 turns the stage off.
func (w *wheel_walker) set_tau(ms float64) {
	if ms == w.tau {
		return
	}
	w.tau = ms
	if ms <= 0 {
		w.alpha = 0
		return
	}
	w.alpha = 1 - math.Exp(-4.0/ms)
}

// dbg is the stage by stage state of the last tick for the forensic log:
// shape target, drift offset, spring velocity.
func (w *wheel_walker) dbg() string {
	return fmt.Sprintf("st=%d:%d dr=%d:%d v=%.2f:%.2f", w.st_x, w.st_y, w.dr_x, w.dr_y, w.spring.vx, w.spring.vy)
}

// hz_lag_alpha is the step of a first order lag whose time constant is m times longer.
func hz_lag_alpha(alpha, m float64) float64 {
	if m == 1 || alpha <= 0 || alpha >= 1 {
		return alpha
	}
	return 1 - math.Pow(1-alpha, 1/m)
}

func (w *wheel_walker) reset() {
	w.path.reset()
	w.spring.reset()
	w.have = false
	w.lseed = false
	w.lseed2 = false
}

// tick advances one tick. last is the ramp position (the caller keeps it), the
// result is its new value, the position to send and whether it differs from
// the previously sent one.
func (w *wheel_walker) tick(last_x, last_y, init_x, init_y, target_x, target_y int32, chain bool, scale float64) (nx, ny, px, py int32, send bool) {
	if chain {
		target_x, target_y = w.shape.apply(init_x, init_y, target_x, target_y, scale)
		target_x, target_y = w.path.aim(init_x, init_y, target_x, target_y)
	}
	w.st_x, w.st_y = target_x, target_y
	nx, ny = update_wheel_xy(last_x, last_y, target_x, target_y)
	sp := 1.0
	if chain {
		lpx, lpy := float64(last_x), float64(last_y)
		if w.lseed {
			lpx, lpy = w.lx, w.ly
			if w.lseed2 {
				lpx, lpy = (1-w.mix)*w.lx+w.mix*w.l2x, (1-w.mix)*w.ly+w.mix*w.l2y
			}
		}
		sp = w.path.move(init_x, init_y, lpx, lpy, w.path.ax, w.path.ay)
	}
	if !chain {
		send = !w.have || nx != w.px || ny != w.py
		w.px, w.py, w.have = nx, ny, true
		w.fx, w.fy = float64(nx), float64(ny)
		return nx, ny, nx, ny, send
	}
	dx, dy := w.drift.step(scale)
	w.dr_x, w.dr_y = dx, dy
	w.spring.seed(last_x, last_y)
	tx, ty := nx+dx, ny+dy
	if w.alpha > 0 {
		if !w.lseed {
			w.lx, w.ly, w.lseed = float64(last_x), float64(last_y), true
		}
		a1 := hz_lag_alpha(w.alpha, sp)
		w.lx += (float64(tx) - w.lx) * a1
		w.ly += (float64(ty) - w.ly) * a1
		ox, oy := w.lx, w.ly
		if w.alpha2 > 0 {
			if !w.lseed2 {
				w.l2x, w.l2y, w.lseed2 = float64(last_x), float64(last_y), true
			}
			a2 := hz_lag_alpha(w.alpha2, sp)
			w.l2x += (float64(tx) - w.l2x) * a2
			w.l2y += (float64(ty) - w.l2y) * a2
			ox = (1-w.mix)*w.lx + w.mix*w.l2x
			oy = (1-w.mix)*w.ly + w.mix*w.l2y
		}
		bx, by := w.path.bulge(init_x, init_y, ox, oy)
		ox, oy = ox+bx, oy+by
		tx, ty = int32(math.Round(ox)), int32(math.Round(oy))
	}
	px, py = w.spring.follow(tx, ty, scale)
	w.fx, w.fy = w.spring.x, w.spring.y // the position before the rounding, for the sub-pixel output
	send = !w.have || px != w.px || py != w.py
	w.px, w.py, w.have = px, py, true
	return nx, ny, px, py, send
}
