package main

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The simulator drives the production stick chain (wheel_walker, the 120 Hz frames, hz_subpx) with
// keyboard patterns and records the stick position the game would see. HZ_SIM_OUT=<file> dumps it
// as csv (scenario,run,t_ms,x,y relative to the stick centre, y down) for tools/hz_path_fit.py.

const (
	simCX, simCY   = int32(430), int32(1308)
	simRange       = int32(230)
	simShiftRange  = int32(307)
	simFramePeriod = 1000.0 / 120
)

type simKeys struct{ up, left, down, right, shift bool }

type simStep struct {
	ms float64
	k  simKeys
}

func (k simKeys) target() (int32, int32) {
	var x, y int32
	if k.up {
		y--
	}
	if k.down {
		y++
	}
	if k.left {
		x--
	}
	if k.right {
		x++
	}
	r := simRange
	if k.shift {
		r = simShiftRange
	}
	if x*y == 0 {
		return simCX + x*r, simCY + y*r
	}
	return simCX + x*r*707/1000, simCY + y*r*707/1000
}

func (k simKeys) zero() bool { return !(k.up != k.down || k.left != k.right) }

// simRun plays the steps through a fresh walker and returns the frames (ms, x, y).
func simRun(steps []simStep, scale, lean float64, subpx bool) (ts, xs, ys []float64) {
	k, c := wheel_spring_for(wheel_settle_ms)
	var w wheel_walker
	w.spring.k, w.spring.c = k, c
	w.set_tau(wheel_rise_tau_ms)
	w.set_tail(wheel_tail_tau_ms, wheel_tail_mix)
	w.path.set(scale, lean)
	var sp hz_subpx
	sp.land()
	lx, ly := simCX+int32(rand.NormFloat64()*3), simCY+int32(rand.NormFloat64()*3)
	w.reset()
	hx, hy := simCX, simCY
	t, nextFrame := 0.0, 0.0
	for _, st := range steps {
		end := t + st.ms
		for ; t < end; t += 4 {
			tx, ty := hx, hy
			if !st.k.zero() {
				tx, ty = st.k.target()
				hx, hy = tx, ty
			}
			lx, ly, _, _, _ = w.tick(lx, ly, simCX, simCY, tx, ty, true, 0.3)
			for nextFrame <= t {
				fx, fy := sp.apply(w.fx, w.fy, false)
				ts, xs, ys = append(ts, nextFrame), append(xs, fx-float64(simCX)), append(ys, fy-float64(simCY))
				nextFrame += simFramePeriod
			}
		}
	}
	return
}

func simDur(mean, sd, lo float64) float64 { return math.Max(lo, mean+sd*rand.NormFloat64()) }

// simCircle: the eight key states around, as fingers roll over WASD.
func simCircle(revs int, cw bool, per float64) []simStep {
	ring := []simKeys{{up: true}, {up: true, right: true}, {right: true}, {down: true, right: true}, {down: true}, {down: true, left: true}, {left: true}, {up: true, left: true}}
	var st []simStep
	for i := 0; i < revs*8; i++ {
		j := i % 8
		if !cw {
			j = (8 - j) % 8
		}
		st = append(st, simStep{simDur(per, per*0.25, 40), ring[j]})
	}
	return st
}

// simAxis: two keys alternating, with the short overlap of a real counter strafe.
func simAxis(a, b simKeys, n int, hold float64) []simStep {
	var st []simStep
	for i := 0; i < n; i++ {
		k := a
		if i%2 == 1 {
			k = b
		}
		st = append(st, simStep{simDur(hold, hold*0.25, 80), k})
		if ov := rand.Float64() * 40; ov > 8 && i+1 < n {
			nx := b
			if i%2 == 1 {
				nx = a
			}
			both := k
			both.up, both.down, both.left, both.right = k.up || nx.up, k.down || nx.down, k.left || nx.left, k.right || nx.right
			st = append(st, simStep{ov, both})
		}
	}
	return st
}

func simScenarios() map[string]func() []simStep {
	return map[string]func() []simStep{
		"circle": func() []simStep { return simCircle(5, rand.Intn(2) == 0, simDur(135, 25, 80)) },
		// the three paces of the real circle capture: 1.7 s, 1.0 s and 0.5 s a turn
		"circle_slow": func() []simStep { return simCircle(4, rand.Intn(2) == 0, simDur(215, 20, 120)) },
		"circle_norm": func() []simStep { return simCircle(6, rand.Intn(2) == 0, simDur(125, 12, 70)) },
		"circle_fast": func() []simStep { return simCircle(10, rand.Intn(2) == 0, simDur(62, 6, 35)) },
		"strafe":      func() []simStep { return simAxis(simKeys{left: true}, simKeys{right: true}, 14, 330) },
		"fwdback":     func() []simStep { return simAxis(simKeys{up: true}, simKeys{down: true}, 14, 380) },
	}
}

var simTunables = map[string]*float64{
	"path_sigma_deg": &path_sigma_deg, "path_sigma_v": &path_sigma_v, "path_limit_deg": &path_limit_deg, "path_sigma_r": &path_sigma_r, "path_limit_r": &path_limit_r,
	"path_wander_deg": &path_wander_deg, "path_wander_r": &path_wander_r, "path_wander_tau": &path_wander_tau,
	"path_ell": &path_ell, "path_ell_hold": &path_ell_hold, "path_kvar": &path_kvar, "path_sp_flip": &path_sp_flip, "path_sp_sd": &path_sp_sd, "path_kh": &path_kh, "path_kv": &path_kv, "path_ko": &path_ko, "path_tau_b": &path_tau_b,
	"path_glide_k": &path_glide_k, "path_glide_min": &path_glide_min, "path_glide_max": &path_glide_max, "path_glide_deg": &path_glide_deg, "path_phi_deg": &path_phi_deg, "path_phi_sd": &path_phi_sd, "path_e3": &path_e3, "path_tauc": &path_tauc, "path_glide_r": &path_glide_r, "path_rc": &path_rc, "path_ring_sp": &path_ring_sp,
}

func simApplySet(t *testing.T, spec string) {
	for _, kv := range strings.Split(spec, ",") {
		if kv = strings.TrimSpace(kv); kv == "" {
			continue
		}
		p := strings.SplitN(kv, "=", 2)
		v, err := strconv.ParseFloat(p[1], 64)
		d, ok := simTunables[p[0]]
		if err != nil || !ok {
			t.Fatalf("HZ_SIM_SET %q", kv)
		}
		*d = v
	}
}

func TestHzSimDump(t *testing.T) {
	out := os.Getenv("HZ_SIM_OUT")
	if out == "" {
		t.Skip("HZ_SIM_OUT not set")
	}
	simApplySet(t, os.Getenv("HZ_SIM_SET"))
	scale, lean := 1.0, 2.0
	if v, err := strconv.ParseFloat(os.Getenv("HZ_SIM_SCALE"), 64); err == nil {
		scale = v
	}
	if v, err := strconv.ParseFloat(os.Getenv("HZ_SIM_LEAN"), 64); err == nil {
		lean = v
	}
	runs := 12
	if v, err := strconv.Atoi(os.Getenv("HZ_SIM_RUNS")); err == nil {
		runs = v
	}
	seed := int64(7)
	if v, err := strconv.ParseInt(os.Getenv("HZ_SIM_SEED"), 10, 64); err == nil {
		seed = v
	}
	rand.Seed(seed)
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fmt.Fprintln(f, "scenario,run,t_ms,x,y")
	for name, gen := range simScenarios() {
		for run := 0; run < runs; run++ {
			ts, xs, ys := simRun(gen(), scale, lean, true)
			for i := range ts {
				fmt.Fprintf(f, "%s,%d,%.2f,%.3f,%.3f\n", name, run, ts[i], xs[i], ys[i])
			}
		}
	}
}
