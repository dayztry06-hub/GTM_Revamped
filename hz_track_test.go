package main

import (
	"math"
	"sync"
	"testing"
	"time"
)

type hz_track_rec struct {
	at          time.Time
	action      int8
	id          int32
	sx, sy, maj int32
}

type hz_track_fake struct {
	mu   sync.Mutex
	recs []hz_track_rec
	done chan int32
}

func (f *hz_track_fake) hz_track_send(a int8, id int32, sx, sy, m int32) {
	f.mu.Lock()
	f.recs = append(f.recs, hz_track_rec{time.Now(), a, id, sx, sy, m})
	f.mu.Unlock()
}
func (f *hz_track_fake) hz_track_done(id int32) { f.done <- id }
func (f *hz_track_fake) hz_track_scale() (float64, float64) {
	return 0x7ffffffe / 2560.0, 0x7ffffffe / 1600.0
}

func hz_track_run(t *testing.T, kind int, drift bool, hold, rate time.Duration, offx, offy float64) (*hz_track_fake, [2]float64) {
	t.Helper()
	prof := hz_real_profile(t)
	p, _, _ := hz_build_params("competitive", prof, nil)
	be := &hz_track_fake{done: make(chan int32, 1)}
	h := hz_new_engine(11, p, nil, nil)
	kx, ky := be.hz_track_scale()
	x0, y0 := int32(1500*kx), int32(800*ky)
	tr := h.track(be, 3, x0, y0, kind, offx, offy, drift)
	end := time.Now().Add(hold)
	var tx, ty float64 = 1500, 800
	for time.Now().Before(end) { // a mouse at about 1000 Hz sweeping 400 px in the hold time
		tx += 400 * float64(rate) / float64(hold)
		tr.set(int32(tx*kx), int32(ty*ky))
		time.Sleep(rate)
	}
	tr.release()
	select {
	case id := <-be.done:
		if id != 3 {
			t.Fatalf("slot %d freed, want 3", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("tracked touch never finished")
	}
	return be, [2]float64{tx, ty}
}

func TestHzTrackedTouchRunsOnTheFrameGrid(t *testing.T) {
	be, last := hz_track_run(t, hz_drag, false, 600*time.Millisecond, time.Millisecond, 0, 0)
	r := be.recs
	if len(r) < 40 {
		t.Fatalf("only %d frames in 600 ms", len(r))
	}
	if r[0].action != TouchActionRequire || r[len(r)-1].action != TouchActionRelease {
		t.Fatalf("first action %d last action %d", r[0].action, r[len(r)-1].action)
	}
	// frame rate: the mouse moved 1000 times a second, the panel sees about 120
	n := 0
	var gaps []float64
	for i := 1; i < len(r)-1; i++ {
		n++
		gaps = append(gaps, float64(r[i].at.Sub(r[i-1].at))/1e6)
	}
	hz := float64(n) / (float64(r[len(r)-2].at.Sub(r[0].at)) / 1e9)
	t.Logf("frames %d, %.1f Hz, gap p5/p50/p95 %.1f/%.1f/%.1f ms", len(r), hz, hz_pct(gaps, 0.05), hz_pct(gaps, 0.5), hz_pct(gaps, 0.95))
	if hz < 100 || hz > 135 {
		t.Errorf("frame rate %.1f Hz", hz)
	}
	// pressure: drag class, real camera contacts median 10.3 (sd 2.5 between contacts), never 0 while down
	var sum float64
	var cnt int
	for _, x := range r[1 : len(r)-1] {
		if x.maj < 1 || x.maj > 40 {
			t.Fatalf("TOUCH_MAJOR %d out of range", x.maj)
		}
		sum += float64(x.maj)
		cnt++
	}
	// the position follows the mouse: the last move frames are within a few px of where the mouse ended
	kx, ky := 0x7ffffffe/2560.0, 0x7ffffffe/1600.0
	lm := r[len(r)-2]
	if d := math.Hypot(float64(lm.sx)/kx-last[0], float64(lm.sy)/ky-last[1]); d > 6 {
		t.Errorf("last frame %.1f px from the mouse", d)
	}
	// the falling frames: the last four moves get smaller
	if r[len(r)-2].maj >= r[len(r)-6].maj {
		t.Errorf("no fall: %d -> %d", r[len(r)-6].maj, r[len(r)-2].maj)
	}
	// no position noise for a view: the sweep is monotonic in x within a pixel
	for i := 2; i < len(r)-1; i++ {
		if float64(r[i].sx)/kx < float64(r[i-1].sx)/kx-0.01 {
			t.Fatalf("view touch stepped backwards at frame %d", i)
		}
	}
}

func TestHzTrackedPointerLandsOffsetAndWanders(t *testing.T) {
	be, _ := hz_track_run(t, hz_press, true, 400*time.Millisecond, 2*time.Millisecond, 7, -5)
	kx, ky := be.hz_track_scale()
	r := be.recs
	if got := float64(r[0].sx)/kx - 1500; math.Abs(got-7) > 3 {
		t.Errorf("landing offset x %.2f, want 7", got)
	}
	if got := float64(r[0].sy)/ky - 800; math.Abs(got+5) > 3 {
		t.Errorf("landing offset y %.2f, want -5", got)
	}
}

// Real camera contacts (212 of the in game capture): TOUCH_MAJOR level median 10.3, within a contact the sd
// is 1.8 (1.3..2.8 for the middle half) because the pressure ramps up or down while the thumb swipes; long
// holds (31) have sd 1.5, p90 2.8.
func TestHzSwipePressureRampsLikeTheCamera(t *testing.T) {
	p := hz_default_params()
	r := hz_new_rng(21)
	var lv, sd []float64
	for i := 0; i < 1500; i++ {
		d := 160 + 340*r.f64()
		rr := r.fork()
		g := hz_new_touch_gen(rr, &p, hz_sample_plan(rr, &p, p.Drag, 1, d), p.Drag, false)
		var m []float64
		for {
			s, done := g.next()
			if done || s.kind == TouchActionRelease {
				break
			}
			m = append(m, float64(s.major))
		}
		if len(m) < 12 {
			continue
		}
		core := m[3 : len(m)-5]
		var a, b float64
		for _, v := range core {
			a += v
		}
		a /= float64(len(core))
		for _, v := range core {
			b += (v - a) * (v - a)
		}
		lv, sd = append(lv, a), append(sd, math.Sqrt(b/float64(len(core))))
	}
	t.Logf("level p5/p50/p95 %.1f/%.1f/%.1f (real 4.8/10.3/14.0), within sd p25/p50/p75 %.2f/%.2f/%.2f (real 1.27/1.82/2.82)",
		hz_pct(lv, 0.05), hz_pct(lv, 0.5), hz_pct(lv, 0.95), hz_pct(sd, 0.25), hz_pct(sd, 0.5), hz_pct(sd, 0.75))
	if m := hz_pct(lv, 0.5); m < 9.2 || m > 11.2 {
		t.Errorf("median level %.1f", m)
	}
	if m := hz_pct(sd, 0.5); m < 1.25 || m > 2.3 {
		t.Errorf("median within sd %.2f, real 1.8", m)
	}
	if q := hz_pct(sd, 0.9); q < 1.9 {
		t.Errorf("p90 within sd %.2f, some swipes must roll (real p75 2.8, the fit reaches about 2.2)", q)
	}
}
