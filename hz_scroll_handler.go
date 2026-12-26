package main

import (
	"strings"
	"time"

	"github.com/bitly/go-simplejson"
)

// scroll_dir is the way the finger moves for one SCROLL key: +1 down the screen, -1 up. "SWIPE": "UP" or "DOWN"
// names it. Without it a wheel up key moves the finger down (the list goes back towards its top) and a wheel
// down key moves it up, like a phone; every other key moves it up.
func scroll_dir(key_name string, action *simplejson.Json) float64 {
	switch strings.ToUpper(action.Get("SWIPE").MustString("")) {
	case "UP":
		return -1
	case "DOWN":
		return 1
	}
	if strings.HasSuffix(key_name, "_UP") {
		return 1
	}
	return -1
}

// scroll_key answers one press of a SCROLL key (one wheel notch): "POS" is the centre of the scroll area in
// screen fractions, optional "AREA": [x0, y0, x1, y1] limits the swipes to the list window.
func (self *TouchHandler) scroll_key(key_name string, action *simplejson.Json) {
	sx, sy := float64(self.rel_screen_x), float64(self.rel_screen_y)
	cx := action.Get("POS").GetIndex(0).MustFloat64() * sx
	cy := action.Get("POS").GetIndex(1).MustFloat64() * sy
	dirn := scroll_dir(key_name, action)
	area := hz_rect{x0: 0, y0: 0, x1: sx, y1: sy}
	if a := action.Get("AREA"); len(a.MustArray()) == 4 {
		area = hz_rect{a.GetIndex(0).MustFloat64() * sx, a.GetIndex(1).MustFloat64() * sy, a.GetIndex(2).MustFloat64() * sx, a.GetIndex(3).MustFloat64() * sy}
	}
	if rt := self.hz_for(action); rt != nil && rt.scroll {
		rt.eng.scroll_notch(int(dirn), cx, cy, area, 1)
		return
	}
	go self.scroll_legacy(cx, cy, dirn)
}

// scroll_legacy is the plain swipe of the stock mapper, used when the humanizer or its SCROLL switch is off:
// 200 px in 10 even steps over 100 ms around the centre.
func (self *TouchHandler) scroll_legacy(cx, cy, dirn float64) {
	const half, steps = 100.0, 10
	tid := self.touch_require(int32(cx), int32(cy-dirn*half), true)
	if tid < 0 {
		return
	}
	for i := 1; i <= steps; i++ {
		time.Sleep(10 * time.Millisecond)
		self.touch_move(tid, int32(cx), int32(cy-dirn*half+dirn*2*half*float64(i)/steps), true)
	}
	self.touch_release(tid)
}
