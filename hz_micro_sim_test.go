package main

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

var microTunables = map[string]*float64{
	"rate": &hz_micro_tuned.Rate, "med": &hz_micro_tuned.Med, "sd": &hz_micro_tuned.Sd, "durmin": &hz_micro_tuned.DurMin, "durmax": &hz_micro_tuned.DurMax,
	"revert": &hz_micro_tuned.Revert, "bound": &hz_micro_tuned.Bound, "dwellmin": &hz_micro_tuned.DwellMin, "dwellmax": &hz_micro_tuned.DwellMax,
	"act": &hz_micro_tuned.Act, "aspect": &hz_micro_tuned.Aspect, "still": &hz_micro_tuned.Still, "stillrate": &hz_micro_tuned.StillRate, "liftp": &hz_micro_tuned.LiftP, "liftmed": &hz_micro_tuned.LiftMed, "liftsd": &hz_micro_tuned.LiftSd, "liftmax": &hz_micro_tuned.LiftMax, "lifthold": &hz_micro_tuned.LiftHold,
}

func microApplySet(t *testing.T, spec string) {
	for _, kv := range strings.Split(spec, ",") {
		if kv = strings.TrimSpace(kv); kv == "" {
			continue
		}
		p := strings.SplitN(kv, "=", 2)
		v, err := strconv.ParseFloat(p[1], 64)
		d, ok := microTunables[p[0]]
		if err != nil || !ok {
			t.Fatalf("HZ_SIM_SET %q", kv)
		}
		*d = v
	}
}

// TestHzMicroDump writes the position of simulated touches with the durations listed in HZ_MICRO_DURS
// (seconds, one per line) as csv: id,dur_ms,t_ms,dx,dy. The tools in /tmp/hc compare it with real touches.
func TestHzMicroDump(t *testing.T) {
	out, durs := os.Getenv("HZ_SIM_OUT"), os.Getenv("HZ_MICRO_DURS")
	if out == "" || durs == "" {
		t.Skip("HZ_SIM_OUT and HZ_MICRO_DURS not set")
	}
	microApplySet(t, os.Getenv("HZ_SIM_SET"))
	rep := 8
	if v, err := strconv.Atoi(os.Getenv("HZ_MICRO_REP")); err == nil {
		rep = v
	}
	seed := uint64(7)
	if v, err := strconv.ParseUint(os.Getenv("HZ_SIM_SEED"), 10, 64); err == nil {
		seed = v
	}
	fi, err := os.Open(durs)
	if err != nil {
		t.Fatal(err)
	}
	defer fi.Close()
	var ds []float64
	sc := bufio.NewScanner(fi)
	for sc.Scan() {
		if v, err := strconv.ParseFloat(strings.TrimSpace(sc.Text()), 64); err == nil {
			ds = append(ds, v*1000)
		}
	}
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	defer w.Flush()
	fmt.Fprintln(w, "id,dur_ms,t_ms,dx,dy")
	p := hz_default_params()
	r := hz_new_rng(seed)
	id := 0
	for _, d := range ds {
		for k := 0; k < rep; k++ {
			rr := r.fork()
			pl := hz_sample_plan(rr, &p, p.Press, 1, d)
			g := hz_new_touch_gen(rr, &p, pl, p.Press, true)
			for {
				s, done := g.next()
				if done {
					break
				}
				fmt.Fprintf(w, "%d,%.1f,%.2f,%.4f,%.4f\n", id, d, s.at, s.dx, s.dy)
				if s.kind == TouchActionRelease {
					break
				}
			}
			id++
		}
	}
}
