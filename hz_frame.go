package main

import (
	"math/rand"
	"runtime"
	"time"
)

// hz_frame_clock paces the report frames of the held stick contact like a panel scan: a
// frame every 1/Hz seconds on a fixed grid, whether or not the finger moved. A real panel
// at 120 Hz reported 8.33 ms between frames, p10 8.26 and p90 8.41, with one finger down
// and with two. The grid is fixed (frame k at base + k/Hz) so the jitter of one frame
// never moves the next one.
type hz_frame_clock struct {
	on     bool
	base   time.Time
	k      int64
	period time.Duration
	jit    time.Duration
}

func (c *hz_frame_clock) start(now time.Time, hz float64) {
	c.on = true
	c.period = time.Duration(float64(time.Second) / hz)
	c.base, c.k = now, 1
	c.jit = hz_frame_jitter()
}

func (c *hz_frame_clock) stop() { c.on = false }

// next is the time of the next frame.
func (c *hz_frame_clock) next() time.Time {
	return c.base.Add(time.Duration(c.k)*c.period + c.jit)
}

// advance moves to the frame after the one sent at now. A stall of three frames or more
// restarts the grid instead of sending a burst to catch up.
func (c *hz_frame_clock) advance(now time.Time) {
	c.k++
	if now.Sub(c.next()) > 2*c.period {
		c.base, c.k = now, 1
	}
	c.jit = hz_frame_jitter()
}

// hz_frame_jitter is the scan time jitter, sd 50 us, at most 120 us either way.
func hz_frame_jitter() time.Duration {
	v := rand.NormFloat64() * 50e3
	if v > 120e3 {
		v = 120e3
	} else if v < -120e3 {
		v = -120e3
	}
	return time.Duration(v)
}

// hz_wait sleeps until deadline. With spin it sleeps to 0.6 ms before and yields in a loop
// for the rest: a plain Sleep(4 ms) came back after 4.45 ms on the phone.
func hz_wait(deadline time.Time, spin bool) {
	d := time.Until(deadline)
	if d <= 0 {
		return
	}
	if !spin {
		time.Sleep(d)
		return
	}
	if d > 700*time.Microsecond {
		time.Sleep(d - 600*time.Microsecond)
	}
	for time.Now().Before(deadline) {
		runtime.Gosched()
	}
}
