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
	s.vx += spring_k*(float64(tx)-s.x) - spring_c*s.vx + scale*spring_noise*rand.NormFloat64()
	s.vy += spring_k*(float64(ty)-s.y) - spring_c*s.vy + scale*spring_noise*rand.NormFloat64()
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
