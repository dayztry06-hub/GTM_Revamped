package main

import (
	"math"
	"math/rand"
)

const (
	shape_theta   = 0.004
	shape_r_mean  = 0.88
	shape_r_sigma = 0.0075
	shape_a_sigma = 0.0036 // stationary sd ~2.3 deg
	shape_a_limit = 0.052  // 3 deg
)

type thumb_shape struct {
	r, a float64
	init bool
}

func (s *thumb_shape) apply(ix, iy, tx, ty int32) (int32, int32) {
	if !s.init {
		s.r = shape_r_mean
		s.init = true
	}
	s.r += -shape_theta*(s.r-shape_r_mean) + shape_r_sigma*rand.NormFloat64()
	s.a += -shape_theta*s.a + shape_a_sigma*rand.NormFloat64()
	s.r = math.Max(0.65, math.Min(1.0, s.r))
	s.a = math.Max(-shape_a_limit, math.Min(shape_a_limit, s.a))
	dx, dy := float64(tx-ix), float64(ty-iy)
	if dx == 0 && dy == 0 {
		return tx, ty
	}
	c, sn := math.Cos(s.a), math.Sin(s.a)
	nx := (dx*c - dy*sn) * s.r
	ny := (dx*sn + dy*c) * s.r
	return ix + int32(math.Round(nx)), iy + int32(math.Round(ny))
}

const (
	spring_k     = 0.0016
	spring_c     = 0.045
	spring_noise = 0.03 // halved from 0.12 gave a 5 px sd wander, this gives about 2.5 px
)

type thumb_spring struct {
	x, y, vx, vy float64
	init         bool
}

func (s *thumb_spring) reset() { s.init = false }

// follow moves one tick towards the target. scale multiplies the noise only (DRIFT_SCALE.WHEEL).
func (s *thumb_spring) follow(tx, ty int32, scale float64) (int32, int32) {
	if !s.init {
		s.x, s.y, s.vx, s.vy = float64(tx), float64(ty), 0, 0
		s.init = true
	}
	s.vx += spring_k*(float64(tx)-s.x) - spring_c*s.vx + scale*spring_noise*rand.NormFloat64()
	s.vy += spring_k*(float64(ty)-s.y) - spring_c*s.vy + scale*spring_noise*rand.NormFloat64()
	s.x += s.vx
	s.y += s.vy
	return int32(math.Round(s.x)), int32(math.Round(s.y))
}
