package main

import (
	"math"
	"math/rand"
)

// WASD wheel position chain: thumb_shape (what the held direction maps to) ->
// thumb_drift (slow offset, in handler.go) -> thumb_spring (finger inertia).
// All three centre on the held target, never on the stick centre.
const (
	shape_theta   = 0.004
	shape_r_sigma = 0.008   // px per tick of radial wander, stationary sd = sigma/sqrt(2*theta) = 0.09 px
	shape_r_mean  = 0.1     // px the held position sits short of the full target distance
	shape_r_limit = 0.25    // px, hard bound of that shortfall (the full target distance is the other bound)
	shape_a_sigma = 0.00156 // stationary sd ~1.0 deg
	shape_a_limit = 0.0314  // 1.8 deg
)

type thumb_shape struct {
	s, a float64 // s: radial shortfall in px (>= 0), a: angle in rad
	init bool
}

func (s *thumb_shape) apply(ix, iy, tx, ty int32) (int32, int32) {
	if !s.init {
		s.s = shape_r_mean
		s.init = true
	}
	s.s += -shape_theta*(s.s-shape_r_mean) + shape_r_sigma*rand.NormFloat64()
	s.a += -shape_theta*s.a + shape_a_sigma*rand.NormFloat64()
	s.s = math.Max(0, math.Min(shape_r_limit, s.s))
	s.a = math.Max(-shape_a_limit, math.Min(shape_a_limit, s.a))
	dx, dy := float64(tx-ix), float64(ty-iy)
	l := math.Hypot(dx, dy)
	if l == 0 {
		return tx, ty
	}
	r := 1.0
	if l > 4 {
		r = 1 - s.s/l // the radial wander is a few pixels, not a share of the distance
	}
	c, sn := math.Cos(s.a), math.Sin(s.a)
	nx := (dx*c - dy*sn) * r
	ny := (dx*sn + dy*c) * r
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
// settles. With the humanizer on the wheel uses a critically damped pair of the
// same character: no overshoot, no undershoot, 98.5% of the distance in 0.33 s.
const (
	wheel_spring_k = 0.0036
	wheel_spring_c = 0.12 // 2*sqrt(k)
)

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
	px, py int32
	have   bool
}

func (w *wheel_walker) reset() {
	w.spring.reset()
	w.have = false
}

// tick advances one tick. last is the ramp position (the caller keeps it), the
// result is its new value, the position to send and whether it differs from
// the previously sent one.
func (w *wheel_walker) tick(last_x, last_y, init_x, init_y, target_x, target_y int32, chain bool, scale float64) (nx, ny, px, py int32, send bool) {
	if chain {
		target_x, target_y = w.shape.apply(init_x, init_y, target_x, target_y)
	}
	nx, ny = update_wheel_xy(last_x, last_y, target_x, target_y)
	if !chain {
		send = !w.have || nx != w.px || ny != w.py
		w.px, w.py, w.have = nx, ny, true
		return nx, ny, nx, ny, send
	}
	dx, dy := w.drift.step(scale)
	px, py = w.spring.follow(nx+dx, ny+dy, scale)
	send = !w.have || px != w.px || py != w.py
	w.px, w.py, w.have = px, py, true
	return nx, ny, px, py, send
}
