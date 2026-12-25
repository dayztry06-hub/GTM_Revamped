package main

import (
	"math"
	"sync/atomic"
)

// hz_track_be is what a tracked touch needs from the touch layer: the slot is allocated by the caller, the
// engine only sends frames for it and says when the slot is free again (after the last falling frame).
type hz_track_be interface {
	hz_track_send(action int8, id int32, sx, sy, major int32)
	hz_track_done(id int32)
	hz_track_scale() (kx, ky float64) // scaled units (0..0x7ffffffe) per px
}

// hz_tracked is a touch that follows a target someone else keeps moving (the mouse pointer, the mouse look
// view): the touch itself runs on the panel frame grid with the TOUCH_MAJOR model of its class, a landing
// offset and, for a held pointer, the micro slides of a resting thumb. The mouse can move at any rate, the
// panel sees one position per frame.
type hz_tracked struct {
	tx, ty atomic.Int64 // target in scaled units
	rel    chan struct{}
	done   chan struct{}
}

func (t *hz_tracked) set(sx, sy int32) {
	t.tx.Store(int64(sx))
	t.ty.Store(int64(sy))
}

func (t *hz_tracked) release() {
	select {
	case t.rel <- struct{}{}:
	default:
	}
}

// hz_track_pos is the scaled position of one frame: the target, the landing offset and the generator's
// offset, all of the last two in px.
func hz_track_pos(tx, ty int64, kx, ky, offx, offy, dx, dy float64) (int32, int32) {
	sx := float64(tx) + (offx+dx)*kx
	sy := float64(ty) + (offy+dy)*ky
	const mx = 0x7ffffffe
	return int32(math.Max(0, math.Min(mx, math.Round(sx)))), int32(math.Max(0, math.Min(mx, math.Round(sy))))
}

// track starts the frames of a touch on slot id that begins at the scaled point sx, sy. kind picks the class
// (hz_drag for the mouse look view, hz_press for the pointer), off is the landing offset in px, drift turns
// the micro slides on (a held pointer) or off (a view that moves anyway).
func (h *hz_engine) track(be hz_track_be, id int32, sx, sy int32, kind int, offx, offy float64, drift bool) *hz_tracked {
	t := &hz_tracked{rel: make(chan struct{}, 1), done: make(chan struct{})}
	t.set(sx, sy)
	now := h.clk.now()
	h.mu.Lock()
	f := h.fatigue_locked(now)
	h.mu.Unlock()
	r := h.fork()
	cls := h.class(kind)
	g := hz_new_touch_gen(r, &h.p, hz_sample_plan(r, &h.p, cls, f, -1), cls, drift)
	go func() {
		defer close(t.done)
		defer be.hz_track_done(id)
		kx, ky := be.hz_track_scale()
		released := false
		for {
			s, done := g.next()
			if done {
				return
			}
			due := now.Add(ms(s.at))
			if !released {
				if h.wait_or_release(due, t.rel) {
					released = true
					g.request_release(float64(h.clk.now().Sub(now)) / 1e6)
					continue
				}
			} else {
				h.clk.sleep_until(due)
			}
			px, py := hz_track_pos(t.tx.Load(), t.ty.Load(), kx, ky, offx, offy, s.dx, s.dy)
			if s.kind == TouchActionRelease {
				be.hz_track_send(TouchActionRelease, id, -1, -1, 0)
				return
			}
			be.hz_track_send(s.kind, id, px, py, s.major)
		}
	}()
	return t
}
