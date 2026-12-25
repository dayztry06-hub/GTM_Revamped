package main

import "math"

// hz_butter2 is a 2nd-order Butterworth low-pass (bilinear transform).
type hz_butter2 struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             float64
}

func hz_new_butter2(fc, fs float64) hz_butter2 {
	w := math.Tan(math.Pi * fc / fs)
	k := math.Sqrt2 * w
	n := 1 / (1 + k + w*w)
	f := hz_butter2{b0: w * w * n, a1: 2 * (w*w - 1) * n, a2: (1 - k + w*w) * n}
	f.b1, f.b2 = 2*f.b0, f.b0
	return f
}

func (f *hz_butter2) step(x float64) float64 {
	y := f.b0*x + f.z1
	f.z1 = f.b1*x - f.a1*y + f.z2
	f.z2 = f.b2*x - f.a2*y
	return y
}

// hz_noise_dt is the fixed internal step of every slow noise source, 250 Hz.
// The filter always runs on this grid, whatever times the caller asks about.
const hz_noise_dt = 4.0

// hz_slow_noise is a mean-reverting (Ornstein-Uhlenbeck) target that gets a
// new random push only every step_min..step_max ms, then passes through a
// 2nd-order Butterworth low-pass and a hard clamp. Starts at 0 (the touch's
// own starting position) and reverts to 0.
//
//	target <- (1-theta)*target + sigma*N(0,1)   at each innovation
//	out    = clamp(butter2(target), +-bound)    every hz_noise_dt
type hz_slow_noise struct {
	r                  *hz_rng
	bound, theta, sig  float64
	step_min, step_max float64
	next, t            float64
	target, out        float64
	lp                 hz_butter2
}

func hz_new_slow_noise(r *hz_rng, bound, theta, sigma, step_min, step_max, cut_hz float64) *hz_slow_noise {
	n := &hz_slow_noise{r: r, bound: bound, theta: theta, sig: sigma, step_min: step_min, step_max: step_max,
		lp: hz_new_butter2(cut_hz, 1000/hz_noise_dt)}
	n.next = r.uni(0, step_max) // random phase so short touches see different parts of the cycle
	return n
}

// at returns the value at t ms since the source started. t must not go back.
func (n *hz_slow_noise) at(t float64) float64 {
	for n.t+hz_noise_dt <= t {
		n.t += hz_noise_dt
		if n.t >= n.next {
			n.target = hz_clamp((1-n.theta)*n.target+n.sig*n.r.norm(), -n.bound, n.bound)
			n.next = n.t + n.r.uni(n.step_min, n.step_max)
		}
		n.out = hz_clamp(n.lp.step(n.target), -n.bound, n.bound)
	}
	return n.out
}

// hz_class holds the budgets of one gesture class. Scale multiplies the drift
// bound and push size (the DRIFT_SCALE config knob), not timing. Peak is the
// window the TOUCH_MAJOR level of a contact of this class is drawn from.
type hz_class struct {
	DriftBound, DriftTheta, DriftSigma float64 // px, per innovation, px
	DriftStepMin, DriftStepMax         float64 // ms between innovations
	DriftCutHz                         float64
	Level                              hz_range // window of the TOUCH_MAJOR level of a contact, raw units
	LevelSd                            float64
	// WanderSd and WanderTau (raw units, ms) replace the global slow level wander of the touch when above 0:
	// real swipes ramp their TOUCH_MAJOR up or down by several units within a contact.
	WanderSd, WanderTau float64
	WanderVar           float64 // log sd of the wander size between contacts: some swipes are steady, some roll
	Revert              float64 // pull of the zigzag back to the level, replaces the global MajorRevert when above 0
	Scale               float64
	Micro               hz_micro_params // slides of a resting finger, replaces the slow drift when Rate > 0
}

func (c hz_class) scaled(k float64) hz_class {
	c.DriftBound *= k
	c.DriftSigma *= k
	return c
}

func (c hz_class) sc() float64 {
	if c.Scale <= 0 {
		return 0
	}
	return c.Scale
}

// drift_noise builds one axis of drift for this class.
func (c hz_class) drift_noise(r *hz_rng, axis_k float64) *hz_slow_noise {
	k := c.sc() * axis_k
	return hz_new_slow_noise(r, c.DriftBound*k, c.DriftTheta, c.DriftSigma*k, c.DriftStepMin, c.DriftStepMax, c.DriftCutHz)
}

// hz_drift2 is a two axis drift where one axis dominates, as a finger's does.
type hz_drift2 struct{ x, y *hz_slow_noise }

func hz_new_drift2(r *hz_rng, c hz_class) *hz_drift2 {
	kx, ky := r.uni(0.8, 1.0), r.uni(0.35, 0.7)
	if r.f64() < 0.5 {
		kx, ky = ky, kx
	}
	return &hz_drift2{c.drift_noise(r.fork(), kx), c.drift_noise(r.fork(), ky)}
}

func (d *hz_drift2) at(t float64) (float64, float64) { return d.x.at(t), d.y.at(t) }
