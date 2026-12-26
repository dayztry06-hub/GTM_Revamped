package main

import (
	"math"
	"sync"
	"time"
)

// hz_scroll_params describe one thumb swipe on a scrolling list. Every number comes from the 860 swipes of
// the real scroll capture (NVT panel, 120 Hz, landscape 2560x1600, loot window, hill climbed in /tmp/sc/fit.py):
//
//	ln v = A0 + A1 ln(D/300) + En*energy + sd*N      v is the mean px/ms between the first frame that moved and the lift
//	ln(dwell+DwOff) = Dw0 + Dw1 ln v + DwSd*N        the thumb sits still after touch down, faster swipes wait less
//	progress along the swipe follows the measured curve of its speed class (hz_scroll_curves), the arc bows
//	to -x by LB*D^LExp px (capped at LCap) like the right thumb does
//
// The swipe lifts while the finger is still moving (long and fast swipes even accelerate into the lift), and
// the last four frames carry the falling TOUCH_MAJOR.
type hz_scroll_params struct {
	A0, A1, En, SdV, SdVEn  float64
	Dw0, Dw1, DwSd, DwOff   float64
	LB, LExp, LCap, LSd     float64
	Pw1, Pw2, Tj            float64
	NotchPx                 [6]float64 // median swipe length in px for 1,2,3,4,5 and 6+ wheel notches
	DSd                     float64    // log sd of the swipe length
	CollectMs               float64    // notches this soon after the first one belong to the same swipe
	GapMed, GapSd           float64    // ms between chained swipes (lift to next touch down), lognormal
	ChainMs                 float64    // a swipe starting within this of the last lift continues the chain
	SpeedScale              float64    // 1 = measured speed
	StartSdX, StartRho      float64    // start x around the scroll centre: sd and lag 1 correlation
	MidA, MidB              float64    // sd of the swipe midpoint around the centre = MidA + MidB*D^2
	SameDirSd0, SameDirSdD  float64    // start y of a chained swipe follows the last start: sd = SameDirSd0 + SameDirSdD*D
	PointerMid              float64    // share of the midpoint spread when the swipe is centred on the vpointer
	MLevel0, MLevel1, MLvSd float64    // TOUCH_MAJOR level = MLevel0 + MLevel1 ln v + MLvSd*N
	MLevelMin, MLevelMax    float64
	ArcFlip                 float64 // share of swipes that bow the other way
	MaxPx                   float64 // longest swipe
	CurveGain               float64 // how far the speed class curves bend away from a straight line (fitted 1.12)
	MinMoveFrames           int
	Enabled                 bool
}

func hz_scroll_defaults() hz_scroll_params {
	return hz_scroll_params{
		A0: 1.6113544, A1: 0.68, En: 0.3020578, SdV: 0.0912344, SdVEn: 0.1733114,
		Dw0: 4.7183217, Dw1: -0.791, DwSd: 0.2601292, DwOff: 2.8066798,
		LB: 0.0026970567, LExp: 1.5071441, LCap: 41.428, LSd: 0.2806907,
		Pw1: 0.0435159, Pw2: 0.0333146, Tj: 0.0397071,
		NotchPx: [6]float64{92, 199, 280, 355, 420, 490}, DSd: 0.2,
		CollectMs: 30, GapMed: 142, GapSd: 0.2, ChainMs: 900, SpeedScale: 1,
		StartSdX: 16, StartRho: 0.42, MidA: 12, MidB: 0.00045,
		SameDirSd0: 8, SameDirSdD: 0.11, PointerMid: 0.4,
		MLevel0: 5.3, MLevel1: 1.32, MLvSd: 0.6, MLevelMin: 3, MLevelMax: 12,
		ArcFlip: 0.05, CurveGain: 1.12, MaxPx: 800, MinMoveFrames: 2, Enabled: true,
	}
}

// hz_scroll_ln_v are the ln v centres of the seven measured speed classes (px/ms bins 0..2.5, 2.5..3.4, 3.4..4.4,
// 4.4..5.6, 5.6..7, 7..9, 9 and up) and hz_scroll_curves the mean progress s(tau)/D of the swipes in each, tau =
// 0..1 in steps of 1/16 over the time from the first moving frame to the lift. Slow swipes slow down into the
// lift, the others speed up.
var hz_scroll_ln_v = [7]float64{0.705, 1.096, 1.331, 1.636, 1.833, 2.042, 2.423}

var hz_scroll_curves = [7][17]float64{
	{0.000, 0.035, 0.071, 0.121, 0.197, 0.286, 0.373, 0.460, 0.544, 0.622, 0.696, 0.766, 0.829, 0.886, 0.928, 0.965, 1.000},
	{0.000, 0.034, 0.068, 0.128, 0.206, 0.289, 0.365, 0.437, 0.506, 0.573, 0.639, 0.703, 0.765, 0.819, 0.873, 0.936, 1.000},
	{0.000, 0.031, 0.061, 0.119, 0.200, 0.279, 0.348, 0.412, 0.474, 0.536, 0.599, 0.661, 0.719, 0.777, 0.843, 0.921, 1.000},
	{0.000, 0.031, 0.065, 0.124, 0.192, 0.253, 0.312, 0.370, 0.430, 0.492, 0.556, 0.622, 0.687, 0.752, 0.822, 0.910, 1.000},
	{0.000, 0.033, 0.068, 0.122, 0.183, 0.241, 0.296, 0.353, 0.412, 0.474, 0.538, 0.604, 0.671, 0.739, 0.812, 0.905, 1.000},
	{0.000, 0.034, 0.070, 0.119, 0.173, 0.227, 0.282, 0.339, 0.397, 0.460, 0.525, 0.592, 0.661, 0.733, 0.811, 0.904, 1.000},
	{0.000, 0.035, 0.070, 0.107, 0.150, 0.197, 0.245, 0.298, 0.354, 0.415, 0.480, 0.549, 0.619, 0.698, 0.793, 0.896, 1.000},
}

// hz_scroll_progress is the progress fraction at tau for a swipe of speed ln v, interpolated between the classes.
func hz_scroll_progress(lnv, tau float64) float64 {
	tau = hz_clamp(tau, 0, 1)
	pos := tau * 16
	i := int(pos)
	if i >= 16 {
		i = 15
	}
	f := pos - float64(i)
	at := func(c int) float64 { return hz_scroll_curves[c][i]*(1-f) + hz_scroll_curves[c][i+1]*f }
	n := len(hz_scroll_ln_v)
	switch {
	case lnv <= hz_scroll_ln_v[0]:
		return at(0)
	case lnv >= hz_scroll_ln_v[n-1]:
		return at(n - 1)
	}
	j := 0
	for j < n-2 && lnv > hz_scroll_ln_v[j+1] {
		j++
	}
	w := (lnv - hz_scroll_ln_v[j]) / (hz_scroll_ln_v[j+1] - hz_scroll_ln_v[j])
	return at(j)*(1-w) + at(j+1)*w
}

// hz_gen_scroll compiles one swipe into timed samples. d is the length in px, dirn +1 moves the finger towards
// +y (down the screen), -1 up. energy 0 is a single deliberate swipe, 1 a flick or a swipe in a fast chain.
// Positions are relative to the touch down point. The returned lnv is the swipe's own speed.
func hz_gen_scroll(r *hz_rng, p *hz_params, fatigue, d, energy, dirn float64) (ss []hz_sample, lnv float64) {
	sp := &p.Scroll
	d = hz_clamp(d, 20, sp.MaxPx)
	sdv := sp.SdV
	if energy > 0.5 {
		sdv = sp.SdVEn
	}
	lnv = sp.A0 + sp.A1*math.Log(d/300) + sp.En*energy + sdv*r.norm() + math.Log(sp.SpeedScale/math.Max(fatigue, 0.2))
	lnv = hz_clamp(lnv, math.Log(0.5), math.Log(25))
	v := math.Exp(lnv)
	tick := p.TickMs
	nmove := int(math.Round(d / v / tick))
	if nmove < sp.MinMoveFrames {
		nmove = sp.MinMoveFrames
	}
	dwell := math.Exp(sp.Dw0+sp.Dw1*lnv+sp.DwSd*r.norm()) - sp.DwOff
	i0 := int(math.Round(dwell / tick))
	if i0 < 0 {
		i0 = 0
	}
	nfr := i0 + 1 + nmove // frames of the contact, index nfr is the release frame

	e1, e2 := sp.Pw1*r.norm(), sp.Pw2*r.norm()
	bow := math.Min(sp.LB*math.Pow(d, sp.LExp), sp.LCap) * math.Exp(sp.LSd*r.norm())
	sgn := -1.0
	if r.f64() < sp.ArcFlip {
		sgn = 1
	}

	cls := hz_class{Level: hz_range{sp.MLevelMin, sp.MLevelMax, 7}, LevelSd: 1, Scale: 1}
	pl := hz_sample_plan(r, p, cls, 1, -1)
	pl.level = hz_clamp(sp.MLevel0+sp.MLevel1*lnv+sp.MLvSd*r.norm(), sp.MLevelMin, sp.MLevelMax)
	g := hz_new_touch_gen(r, p, pl, cls, false)
	g.fd = nfr - hz_down_frames // the last four frames fall while the finger is still moving
	if g.fd < 1 {
		g.fd = 1
	}

	ss = make([]hz_sample, 0, nfr+1)
	t := 0.0
	var px, py float64
	for k := 0; k < nfr; k++ {
		if k > 0 {
			t += tick * (1 + sp.Tj*0.5*r.norm())
		}
		tau := 0.0
		if k > i0 {
			tau = float64(k-i0) / float64(nmove)
		}
		pr := tau + sp.CurveGain*(hz_scroll_progress(lnv, tau)-tau) + e1*math.Sin(math.Pi*tau) + e2*math.Sin(2*math.Pi*tau)
		if tau >= 1 {
			pr = 1
		}
		pr = hz_clamp(pr, 0, 1)
		px = sgn * bow * math.Sin(math.Pi*math.Pow(tau, 1.1))
		py = dirn * pr * d
		kind := int8(TouchActionMove)
		if k == 0 {
			kind = TouchActionRequire
		}
		ss = append(ss, hz_sample{at: t, kind: kind, dx: px, dy: py, major: int32(math.Round(g.eval(float64(k)*tick + 1e-6)))})
	}
	t += tick * (1 + sp.Tj*0.5*r.norm())
	ss = append(ss, hz_sample{at: t, kind: TouchActionRelease, dx: px, dy: py})
	return ss, lnv
}

// hz_is_scroll_wheel_key: the vertical wheel keys the layout editor offers (the horizontal wheel has no scroll model).
func hz_is_scroll_wheel_key(key string) bool { return key == "REL_WHEEL_UP" || key == "REL_WHEEL_DOWN" }

// hz_rect is a scroll area in px. The zero value means no limit.
type hz_rect struct{ x0, y0, x1, y1 float64 }

func (a hz_rect) empty() bool { return a.x1 <= a.x0 || a.y1 <= a.y0 }

// hz_scroller turns wheel notches into thumb swipes. Notches that arrive within CollectMs of the first one
// make one swipe (1 notch is a short nudge, 3 or 4 a long swipe, 6 or more a flick); notches that arrive while
// a swipe is under way queue up and become the next swipe of a chain, started a human gap after the lift.
type hz_scroller struct {
	mu         sync.Mutex
	n          [2]int // pending notches, 0 = finger up, 1 = finger down
	first      time.Time
	cx, cy     float64
	area       hz_rect
	mid_scale  float64
	running    bool
	chain      int
	last_end   time.Time
	last_dir   float64
	last_start hz_pt
	last_d     float64
	ax         float64 // lag 1 state of the start x offset
}

// scroll_notch queues one wheel notch. dirn +1 moves the finger down the screen, -1 up. cx,cy is the centre
// of the scroll area in px, area limits the swipe (zero value: the whole screen given by lim). mid_scale scales
// the spread of the swipe around the centre (1 for a fixed scroll area, less when it follows the vpointer).
func (h *hz_engine) scroll_notch(dirn int, cx, cy float64, area hz_rect, mid_scale float64) {
	s := &h.sc
	s.mu.Lock()
	if s.n[0]+s.n[1] == 0 {
		s.first = h.clk.now()
	}
	if dirn < 0 {
		s.n[0]++
	} else {
		s.n[1]++
	}
	s.cx, s.cy, s.area, s.mid_scale = cx, cy, area, mid_scale
	start := !s.running
	s.running = true
	s.mu.Unlock()
	if start {
		go h.scroll_run()
	}
}

func (h *hz_engine) scroll_run() {
	s := &h.sc
	for {
		s.mu.Lock()
		if s.n[0]+s.n[1] == 0 {
			s.running = false
			s.mu.Unlock()
			return
		}
		first := s.first
		s.mu.Unlock()
		h.mu.Lock()
		collect := ms(h.p.Scroll.CollectMs * math.Exp(0.2*h.rng.norm()))
		h.mu.Unlock()
		h.clk.sleep_until(first.Add(collect))
		s.mu.Lock()
		up, down := s.n[0], s.n[1]
		s.n = [2]int{}
		cx, cy, area, ms_ := s.cx, s.cy, s.area, s.mid_scale
		s.mu.Unlock()
		net := down - up
		if net == 0 {
			continue
		}
		dirn := 1.0
		if net < 0 {
			dirn, net = -1, -net
		}
		h.scroll_swipe(net, dirn, cx, cy, area, ms_)
	}
}

// scroll_dist draws the swipe length for n notches.
func (h *hz_engine) scroll_dist(r *hz_rng, n int) float64 {
	sp := &h.p.Scroll
	i := n - 1
	if i > 5 {
		i = 5
	}
	med := sp.NotchPx[i]
	if n > 6 { // a hard spin queues many notches: a longer swipe, but the capture's flicks stay below 560 px, more scroll comes as more swipes
		med = math.Min(med*math.Pow(float64(n)/6, 0.3), 560)
	}
	return hz_clamp(med*math.Exp(sp.DSd*r.norm()), 25, sp.MaxPx)
}

// scroll_plan makes every choice of one swipe that is not about its frames: whether it continues a chain, its
// length, where it starts and when. It does not sleep, so tests can drive it with a virtual clock.
type hz_scroll_plan struct {
	start     time.Time
	base      hz_pt
	d, energy float64
	dirn      float64
	chained   bool
}

func (h *hz_engine) scroll_decide(r *hz_rng, n int, dirn, cx, cy float64, area hz_rect, mid_scale float64, now time.Time) hz_scroll_plan {
	s := &h.sc
	sp := &h.p.Scroll
	pl := hz_scroll_plan{dirn: dirn}
	s.mu.Lock()
	defer s.mu.Unlock()
	chained := !s.last_end.IsZero() && now.Sub(s.last_end) < ms(sp.ChainMs)
	if chained {
		s.chain++
	} else {
		s.chain = 1
	}
	pl.chained = chained
	d := h.scroll_dist(r, n)
	pl.d = d
	if n >= 6 || s.chain >= 2 {
		pl.energy = 1
	}
	start := now
	if chained {
		gap := r.lognorm(math.Log(sp.GapMed), sp.GapSd)
		if t := s.last_end.Add(ms(gap)); t.After(start) {
			start = t
		}
	}
	pl.start = start
	// start x: a lag 1 series around the centre, the same one for every swipe
	s.ax = sp.StartRho*s.ax + math.Sqrt(1-sp.StartRho*sp.StartRho)*sp.StartSdX*r.norm()
	x := cx + s.ax
	var y float64
	if chained && s.last_dir == dirn {
		y = s.last_start.y + (sp.SameDirSd0+sp.SameDirSdD*s.last_d)*r.norm()
	} else {
		mid := cy + mid_scale*math.Sqrt(sp.MidA*sp.MidA+sp.MidB*d*d)*r.norm()
		y = mid - dirn*d/2
	}
	if !area.empty() {
		if d > (area.y1-area.y0)*0.95 {
			d = (area.y1 - area.y0) * 0.95
			pl.d = d
		}
		lo, hi := area.y0, area.y1
		if dirn < 0 {
			lo += d
		} else {
			hi -= d
		}
		y = hz_clamp(y, lo, hi)
		x = hz_clamp(x, area.x0, area.x1)
	}
	pl.base = hz_pt{x, y}
	s.last_dir, s.last_start, s.last_d = dirn, pl.base, d
	return pl
}

func (h *hz_engine) scroll_swipe(n int, dirn, cx, cy float64, area hz_rect, mid_scale float64) {
	r := h.fork()
	now := h.clk.now()
	h.mu.Lock()
	f := h.fatigue_locked(now)
	h.mu.Unlock()
	pl := h.scroll_decide(r, n, dirn, cx, cy, area, mid_scale, now)
	h.mu.Lock()
	start := h.stagger_locked(pl.start)
	h.mu.Unlock()
	ss, _ := hz_gen_scroll(r, &h.p, f, pl.d, pl.energy, dirn)
	h.play_samples(start, pl.base, ss)
	h.sc.mu.Lock()
	h.sc.last_end = h.clk.now()
	h.sc.mu.Unlock()
}
