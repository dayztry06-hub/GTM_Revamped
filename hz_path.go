package main

import (
	"math"
	"math/rand"
)

// hz_thumb_path shapes where a WASD-held stick touch goes, the way a real thumb moves it:
//
//   - aim: every new held direction gets its own small aim error (angle and reach), a slow wander
//     while it is held, and a lean toward the thumb's side. A key never lands on exactly 0, 45, 90 degrees.
//   - bulge: a move from one held direction to the next is not a straight chord. Moves between points
//     of the ring bulge outward (so circle motion rounds into a loop instead of an octagon); moves
//     through the middle bulge to the thumb's side (the lens of a real strafe, the bow of a
//     forward or back sweep).
//
// All the constants below were fitted to 325 real movement segments of the 300 s in game capture and
// the guided strafe capture by a hill climb over the production walker (hz_stick_sim_test.go,
// HZ_SIM_SET and HZ_SIM_OUT), checked in hz_path_test.go.
type hz_thumb_path struct {
	scale, lean float64 // amplitude (0 = off, 1 = measured) and extra lean of upward pushes, degrees

	have_e   bool
	ell, phi float64 // the thumb's reach is an ellipse: its size (share) and tilt (radians), per touch

	have_t   bool
	rvx, rvy float64 // raw target vector of the current hold
	dth, dr  float64 // aim error of the current hold: degrees, share of the reach
	wth, wr  float64 // slow wander inside the hold

	have_seg       bool
	sx, sy, ex, ey float64 // start and end of the current move
	nx, ny, kap    float64 // bulge direction and size (share of the chord)
	ring           bool    // the move runs along the ring: the radius is held instead of a bulge
	sp             float64 // lag time of this move relative to the fitted one
	bx, by         float64 // the bulge as it is now (smoothed)
}

var (
	path_sigma_deg  = 3.3   // aim error per hold, sd in degrees, for holds along the horizontal
	path_sigma_v    = 4.0   // same along the vertical (real is looser, kept at half so a held W or S stays tight)
	path_limit_deg  = 13.0  // bound of it
	path_sigma_r    = 0.04  // reach error per hold, share
	path_limit_r    = 0.09  // bound of it
	path_wander_deg = 0.7   // wander inside a hold, stationary sd
	path_wander_r   = 0.012 // same for the reach, share
	path_wander_tau = 90.0  // ticks (360 ms)
	path_kh         = 0.077 // bulge of a horizontal move through the middle, share of the chord (real strafe 0.05, in play 0.06 to 0.08)
	path_kv         = 0.12  // bulge of a vertical move through the middle (real 0.10 to 0.12, held at about 0.08 on purpose, a held W or S should not look bent)
	path_ko         = 1.0   // share of the circle's own bulge that a move along the ring keeps
	path_tau_b      = 4.3   // ticks (17 ms): how fast the bulge follows its target
	path_bulge_max  = 100.0 // px, no move bows further than this (real p90: 0.3 of a 350 px move)
	path_min_chord  = 40.0  // px, shorter moves stay straight
	path_new_move   = 6.0   // px, a target that moved this far starts a new move
	path_ell        = 0.092 // largest ellipse of the reach (share of the radius), per touch 40% to 100% of it
	path_kvar       = 0.5   // sd of the log of the bulge size, per move
	path_sp_flip    = 1.75  // lag time of a move that does not start from rest, relative to a push from rest (real strafe sweeps peak at 2800 px/s, pushes at 3500)
	path_sp_sd      = 0.37  // sd of the log of the lag time, per move (real peak speeds p10 to p90: 1900 to 3400 px/s)
)

// path_pref is the side a thumb bulges to when a move runs through the middle: up and to the right
// of the travel in the screen (real strafes bulge forward, real forward moves bulge to the right).
var path_pref = [2]float64{0.77, -0.64}

func (t *hz_thumb_path) reset() { *t = hz_thumb_path{scale: t.scale, lean: t.lean} }

func (t *hz_thumb_path) set(scale, lean float64) {
	t.scale, t.lean = scale, lean
}

func path_ou(x, sd, tau float64, n float64) float64 {
	return x - x/tau + sd*math.Sqrt(2/tau)*n
}

// aim returns the target of the hold with its aim error. ix, iy is the stick centre.
func (t *hz_thumb_path) aim(ix, iy, tx, ty int32) (int32, int32) {
	norm := rand.NormFloat64
	if t.scale <= 0 {
		return tx, ty
	}
	vx, vy := float64(tx-ix), float64(ty-iy)
	r := math.Hypot(vx, vy)
	if r < 1 {
		return tx, ty
	}
	if !t.have_t || math.Hypot(vx-t.rvx, vy-t.rvy) > path_new_move {
		t.have_t, t.rvx, t.rvy = true, vx, vy
		a0 := math.Atan2(-vy, vx)
		sd := math.Hypot(path_sigma_deg*math.Cos(a0), path_sigma_v*math.Sin(a0))
		t.dth = math.Max(-path_limit_deg, math.Min(path_limit_deg, sd*norm()))
		t.dr = math.Max(-path_limit_r, math.Min(path_limit_r, path_sigma_r*norm()))
	}
	t.wth = path_ou(t.wth, path_wander_deg, path_wander_tau, norm())
	t.wr = path_ou(t.wr, path_wander_r, path_wander_tau, norm())
	if !t.have_e {
		t.have_e, t.ell, t.phi = true, path_ell*(0.4+0.6*rand.Float64()), rand.Float64()*math.Pi
	}
	ang := math.Atan2(-vy, vx)
	r *= 1 + t.ell*t.scale*math.Cos(2*(ang-t.phi))
	lean := t.lean * math.Max(0, math.Sin(ang))
	ang += (t.dth + t.wth + lean) * t.scale * math.Pi / 180
	r *= 1 + (t.dr+t.wr)*t.scale
	return ix + int32(math.Round(r*math.Cos(ang))), iy + int32(math.Round(-r*math.Sin(ang)))
}

// plan fixes the direction and size of the bulge of the move s -> e.
func (t *hz_thumb_path) plan(ix, iy float64) {
	cx, cy := t.ex-t.sx, t.ey-t.sy
	l := math.Hypot(cx, cy)
	t.kap, t.ring = 0, false
	if l < path_min_chord {
		return
	}
	ux, uy := cx/l, cy/l
	px, py := -uy, ux                           // one perpendicular of the move
	dc := math.Abs((ix-t.sx)*uy - (iy-t.sy)*ux) // distance of the centre from the line of the move
	rr := math.Max(math.Hypot(t.sx-ix, t.sy-iy), math.Hypot(t.ex-ix, t.ey-iy))
	if rr > 1 && dc > 0.5*rr {
		// along the ring: the thumb keeps its radius, so the chord of the keys becomes an arc of a loop
		t.ring = true
	} else {
		t.kap = math.Hypot(path_kh*ux, path_kv*uy)
		if px*path_pref[0]+py*path_pref[1] < 0 {
			px, py = -px, -py
		}
	}
	t.kap *= t.scale * math.Max(0.4, math.Min(1.9, math.Exp(path_kvar*rand.NormFloat64())))
	t.nx, t.ny = px, py
}

// move tells the path where the lagged position (lx, ly) is when the aimed target (tx, ty) changes:
// a new move starts there. It returns the lag time of the move relative to the fitted one: a
// thumb does not make every move equally fast.
func (t *hz_thumb_path) move(ix, iy int32, lx, ly float64, tx, ty int32) float64 {
	if t.scale <= 0 {
		return 1
	}
	if !t.have_seg || math.Hypot(float64(tx)-t.ex, float64(ty)-t.ey) > path_new_move {
		t.have_seg = true
		t.sx, t.sy, t.ex, t.ey = lx, ly, float64(tx), float64(ty)
		t.plan(float64(ix), float64(iy))
		base := 1.0
		if math.Hypot(lx-float64(ix), ly-float64(iy)) > 0.35*math.Hypot(float64(tx-ix), float64(ty-iy)) {
			base = path_sp_flip
		}
		t.sp = math.Max(0.6, math.Min(2.2, base*math.Exp(path_sp_sd*rand.NormFloat64())))
	}
	if t.sp == 0 {
		return 1
	}
	return 1 + (t.sp-1)*t.scale
}

// bulge returns the offset to add to the lagged position (lx, ly) on its way to the end of the current move.
func (t *hz_thumb_path) bulge(ix, iy int32, lx, ly float64) (float64, float64) {
	if t.scale <= 0 || !t.have_seg {
		return 0, 0
	}
	wx, wy := 0.0, 0.0
	if t.kap > 0 || t.ring {
		cx, cy := t.ex-t.sx, t.ey-t.sy
		l2 := cx*cx + cy*cy
		p := math.Max(0, math.Min(1, ((lx-t.sx)*cx+(ly-t.sy)*cy)/l2))
		if t.ring {
			ci, cj := float64(ix), float64(iy)
			want := math.Hypot(t.sx-ci, t.sy-cj)*(1-p) + math.Hypot(t.ex-ci, t.ey-cj)*p
			if d := math.Hypot(lx-ci, ly-cj); d > 1 && want > d {
				k := path_ko * t.scale * (want - d) / d
				wx, wy = (lx-ci)*k, (ly-cj)*k
			}
		} else {
			b := math.Min(path_bulge_max*t.scale, t.kap*math.Sqrt(l2)) * 4 * p * (1 - p)
			wx, wy = t.nx*b, t.ny*b
		}
	}
	t.bx += (wx - t.bx) / path_tau_b
	t.by += (wy - t.by) / path_tau_b
	return t.bx, t.by
}
