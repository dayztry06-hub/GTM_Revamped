package main

import (
	"sync/atomic"
	"time"
)

var smart_toggle_gen int64

func smart_toggle_bump() int64 {
	return atomic.AddInt64(&smart_toggle_gen, 1)
}

func (self *TouchHandler) smart_toggle_close(release_mouse, execTouch bool, x_end, y_end int32, resume_delay int) {
	gen := smart_toggle_bump()
	if execTouch {
		tid := self.touch_require(x_end, y_end, true)
		time.Sleep(time.Duration(8) * time.Millisecond)
		self.touch_release(tid)
	}
	if !release_mouse {
		return
	}
	if resume_delay > 0 {
		time.Sleep(time.Duration(resume_delay) * time.Millisecond)
	}
	if atomic.LoadInt64(&smart_toggle_gen) != gen {
		return
	}
	self.view_lock.Lock()
	self.view_id = self.touch_release(self.view_id)
	self.view_lock.Unlock()
	self.map_temporary_off = false
	self.map_switch_signal <- true
}
