package main

import (
	"encoding/json"
	"math"
	"os"
	"testing"
	"time"
)

// TestHzScrollDump writes simulated swipes for the python comparison when HZ_SCROLL_DUMP names a file.
func TestHzScrollDump(t *testing.T) {
	path := os.Getenv("HZ_SCROLL_DUMP")
	if path == "" {
		t.Skip()
	}
	type sw struct {
		D, E    float64
		T, X, Y []float64
		M       []int32
	}
	var in []struct{ D, E float64 }
	b, _ := os.ReadFile(os.Getenv("HZ_SCROLL_IN"))
	if err := json.Unmarshal(b, &in); err != nil {
		t.Fatal(err)
	}
	p := hz_default_params()
	r := hz_new_rng(11)
	var out []sw
	for rep := 0; rep < 4; rep++ {
		for _, a := range in {
			ss, _ := hz_gen_scroll(r.fork(), &p, 1, a.D, a.E, 1)
			o := sw{D: a.D, E: a.E}
			for _, s := range ss {
				if s.kind == TouchActionRelease {
					continue
				}
				o.T = append(o.T, s.at)
				o.X = append(o.X, s.dx)
				o.Y = append(o.Y, s.dy)
				o.M = append(o.M, s.major)
			}
			out = append(out, o)
		}
	}
	b, _ = json.Marshal(out)
	os.WriteFile(path, b, 0o644)
	_ = math.Pi
}

// TestHzScrollChainDump spins a virtual wheel through the real engine and writes the swipes when HZ_SCROLL_CHAIN
// names a file: the plots compare the lift to touch down gaps and the start spots with the capture.
func TestHzScrollChainDump(t *testing.T) {
	path := os.Getenv("HZ_SCROLL_CHAIN")
	if path == "" {
		t.Skip()
	}
	rec := &hz_rec{t0: time.Now()}
	h := hz_new_engine(31, hz_default_params(), rec, nil)
	win := hz_rect{0, 0, 2560, 1600}
	for burst := 0; burst < 24; burst++ {
		dirn := -1
		if burst%3 == 2 {
			dirn = 1
		}
		n := 3 + burst%5*6
		for i := 0; i < n; i++ {
			h.scroll_notch(dirn, 1700, 800, win, 1)
			time.Sleep(14 * time.Millisecond)
		}
		time.Sleep(1300 * time.Millisecond)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	type sw struct{ Down, Up, Y0, Y1, X0 float64 }
	var out []sw
	var cur sw
	for _, e := range rec.ev {
		switch e.kind {
		case "down":
			cur = sw{Down: e.at, Y0: e.y, Y1: e.y, X0: e.x}
		case "move":
			cur.Y1 = e.y
		case "up":
			cur.Up = e.at
			out = append(out, cur)
		}
	}
	b, _ := json.Marshal(out)
	os.WriteFile(path, b, 0o644)
}
