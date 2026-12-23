package main

import (
	"fmt"
	"sync"
)

// hz_major_stats counts what the uinput writer really sends as
// ABS_MT_TOUCH_MAJOR per slot, so a size reading on the device can be compared
// with the raw numbers that left the process (Android size = raw / axis max).
type hz_major_stats struct {
	mu sync.Mutex
	s  [16]struct {
		n        int
		last     int32
		min, max int32
	}
}

var hz_stats hz_major_stats
var hz_stats_once sync.Once

func hz_note_major(id, v int32) {
	if id < 0 || int(id) >= len(hz_stats.s) {
		return
	}
	hz_stats.mu.Lock()
	e := &hz_stats.s[id]
	if e.n == 0 || v < e.min {
		e.min = v
	}
	if e.n == 0 || v > e.max {
		e.max = v
	}
	e.last = v
	e.n++
	hz_stats.mu.Unlock()
}

// drain returns one line per slot that sent anything since the last call and
// resets the counters.
func (h *hz_major_stats) drain(axis_max float64) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for i := range h.s {
		e := &h.s[i]
		if e.n == 0 {
			continue
		}
		out = append(out, fmt.Sprintf("touch_major sent slot=%d n=%d raw last=%d min=%d max=%d  size last=%.3f max=%.3f (raw/%v)",
			i, e.n, e.last, e.min, e.max, float64(e.last)/axis_max, float64(e.max)/axis_max, axis_max))
		e.n = 0
	}
	return out
}
