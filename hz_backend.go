package main

import (
	"time"

	"github.com/bitly/go-simplejson"
)

// hz_resolve_attrs picks size and pressure for a pack. Order: values set by
// the humanizer, else the slot synthesizer (humanizer on, legacy touch such
// as camera or wheel), else the pre-humanizer constants.
func hz_resolve_attrs(p touch_control_pack, fresh bool) (major, pressure int32) {
	if p.pressure > 0 {
		m := p.major
		if m <= 0 {
			m = 4
		}
		return m, p.pressure
	}
	if a := hz_attrs.Load(); a != nil {
		return a.value(p.id, fresh)
	}
	return 4, 255
}

// hz_runtime is what the handler reads on every key event.
type hz_runtime struct {
	eng      *hz_engine
	misclick bool
	floor    bool
	hold     bool
}

// hz_configure reads the HUMANIZE block of the layout file:
//
//	"HUMANIZE": {"ENABLE": true, "PROFILE": "full"|"competitive", "SEED": 0, "MISCLICK": true, "FLOOR": true, "HOLD": true}
//
// ENABLE false or a missing block leaves every code path as it was.
func (self *TouchHandler) hz_configure(cfg *simplejson.Json) {
	b := cfg.Get("HUMANIZE")
	if !b.Get("ENABLE").MustBool(false) {
		self.hz.Store(nil)
		hz_attrs.Store(nil)
		return
	}
	prev := self.hz.Load()
	comp := b.Get("PROFILE").MustString("full") == "competitive"
	rt := &hz_runtime{
		misclick: b.Get("MISCLICK").MustBool(!comp),
		floor:    b.Get("FLOOR").MustBool(!comp),
		hold:     b.Get("HOLD").MustBool(true),
	}
	if prev != nil {
		rt.eng = prev.eng // keep session clock and rng across hot reloads
	} else {
		seed := uint64(b.Get("SEED").MustInt64(0))
		rt.eng = hz_new_engine(seed, hz_profile(b.Get("PROFILE").MustString("full")), self, nil)
		hz_attrs.Store(hz_new_slot_attrs(seed^uint64(time.Now().UnixNano()), hz_profile(b.Get("PROFILE").MustString("full"))))
	}
	rt.eng.misclick_enabled = rt.misclick
	self.hz.Store(rt)
	logger.Infof("humanizer on: misclick=%v floor=%v hold=%v", rt.misclick, rt.floor, rt.hold)
}

// hz_for returns the humanizer for one key, or nil when it is off globally or
// the key sets "HUMANIZE": false. Independent of the profile.
func (self *TouchHandler) hz_for(action *simplejson.Json) *hz_runtime {
	rt := self.hz.Load()
	if rt == nil || !action.Get("HUMANIZE").MustBool(true) {
		return nil
	}
	return rt
}

func (self *TouchHandler) tap_legacy(x, y int32) {
	tid := self.touch_require(x, y, true)
	time.Sleep(8 * time.Millisecond)
	self.touch_release(tid)
}

func (self *TouchHandler) hz_scaled(x, y float64) (int32, int32) {
	x = hz_clamp(x, 0, float64(self.rel_screen_x))
	y = hz_clamp(y, 0, float64(self.rel_screen_y))
	return int32(x * 0x7ffffffe / float64(self.rel_screen_x)), int32(y * 0x7ffffffe / float64(self.rel_screen_y))
}

func (self *TouchHandler) send_touch_control_pack_ex(action int8, id, x, y, major, pressure int32) {
	self.touch_control_func(touch_control_pack{
		action: action, id: id, x: x, y: y,
		screen_x: self.screen_x, screen_y: self.screen_y,
		major: major, pressure: pressure,
	})
}

func (self *TouchHandler) hz_require(x, y float64, major, pressure int32) int32 {
	self.touch_control_lock.Lock()
	defer self.touch_control_lock.Unlock()
	for i, v := range self.allocated_id {
		if !v {
			self.allocated_id[i] = true
			sx, sy := self.hz_scaled(x, y)
			self.send_touch_control_pack_ex(TouchActionRequire, int32(i), sx, sy, major, pressure)
			return int32(i)
		}
	}
	return -1
}

func (self *TouchHandler) hz_move(id int32, x, y float64, major, pressure int32) {
	self.touch_control_lock.Lock()
	defer self.touch_control_lock.Unlock()
	if id != -1 && self.allocated_id[id] {
		sx, sy := self.hz_scaled(x, y)
		self.send_touch_control_pack_ex(TouchActionMove, id, sx, sy, major, pressure)
	}
}

func (self *TouchHandler) hz_release(id int32) { self.touch_release(id) }

// tap_sync injects one tap and returns when it is finished. With the
// humanizer on it uses the sampled model, otherwise the old 8ms tap.
// click=true allows the floor and decoy rules (plain CLICK keys only).
func (self *TouchHandler) tap_sync(key string, x, y int32, click bool) {
	if rt := self.hz.Load(); rt != nil {
		rt.eng.tap(key, float64(x), float64(y), hz_tap_opts{floor: click && rt.floor, misclick: click && rt.misclick})
		return
	}
	self.tap_legacy(x, y)
}
