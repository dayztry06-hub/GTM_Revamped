package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/bitly/go-simplejson"
)

// hz_resolve_attrs picks TOUCH_MAJOR for a pack: the value the humanizer set,
// else the slot synthesizer (humanizer on, legacy touch such as camera or
// wheel), else the pre-humanizer constant. Pressure is not a per touch value
// any more: the device declares ABS_MT_PRESSURE max 1 and the uinput writer
// sends 1 on touch down, nothing while held, 0 on release.
func hz_resolve_attrs(p touch_control_pack, fresh bool) int32 {
	if p.major > 0 {
		return p.major
	}
	if a := hz_attrs.Load(); a != nil {
		return a.value(p.id, fresh)
	}
	return 4
}

// hz_runtime is what the handler reads on every key event.
type hz_runtime struct {
	eng         *hz_engine
	misclick    bool
	floor       bool
	hold        bool
	wheel       bool
	wm          hz_wheel_motion
	land        *hz_lander // nil = the legacy uniform offset
	track       bool       // mouse look view and vpointer touches run on the frame engine (HUMANIZE.POINTER)
	scroll      bool       // wheel notches become measured thumb swipes (HUMANIZE.SCROLL.ENABLED)
	scroll_keys bool       // a CLICK on a wheel key scrolls (HUMANIZE.SCROLL.WHEEL_KEYS)
}

// hz_configure reads the HUMANIZE block of the layout file:
//
//	"HUMANIZE": {"ENABLED": true, "PROFILE": "full"|"competitive", "SEED": 0, "MISCLICK": true, "FLOOR": true, "HOLD": true,
//	             "WHEEL": true, "DRIFT_SCALE": {"CLICK": 1, "PRESS": 1, "WHEEL": 1, "DRAG": 1},
//	             "TOUCH_SIGNATURE": {...}, "TAP_DURATION_MS": {...}, "INTER_TAP_GAP_MS": {...}}
//
// ENABLED and ENABLE both work. WHEEL is the master switch of the WASD wheel
// thumb chain (shape, drift, spring) while the humanizer is on; DRIFT_SCALE.WHEEL
// scales that chain. Parameter order: built in profile, touch_profile.json next
// to the layout file (or HUMANIZE.TOUCH_PROFILE), then the block itself.
//
// ENABLED false or a missing block leaves every code path as it was.
func (self *TouchHandler) hz_configure(cfg *simplejson.Json, mapper_path string) {
	b := cfg.Get("HUMANIZE")
	if !b.Get("ENABLED").MustBool(b.Get("ENABLE").MustBool(false)) {
		self.hz.Store(nil)
		hz_attrs.Store(nil)
		return
	}
	prev := self.hz.Load()
	pname := b.Get("PROFILE").MustString("full")
	comp := pname == "competitive"
	rt := &hz_runtime{
		misclick:    b.Get("MISCLICK").MustBool(!comp),
		floor:       b.Get("FLOOR").MustBool(!comp),
		hold:        b.Get("HOLD").MustBool(true),
		wheel:       b.Get("WHEEL").MustBool(true),
		track:       b.Get("POINTER").MustBool(true),
		scroll:      b.Get("SCROLL").Get("ENABLED").MustBool(true),
		scroll_keys: b.Get("SCROLL").Get("WHEEL_KEYS").MustBool(true),
	}
	var prof *hz_profile_file
	ppath := b.Get("TOUCH_PROFILE").MustString(filepath.Join(filepath.Dir(mapper_path), "touch_profile.json"))
	if f, err := hz_load_profile_file(ppath); err == nil {
		prof = f
		if f.Meta.Schema != "slots-1" {
			logger.Warnf("humanizer: %s is not a slot aware profile (meta.schema slots-1), ignored. Regenerate it with tools/extract_touch_profile_slots.py", ppath)
		}
	} else if !os.IsNotExist(err) {
		logger.Errorf("humanizer: cannot read %s: %v", ppath, err)
	}
	blk, _ := b.Interface().(map[string]any)
	params, used, legacy, err := hz_build_params_ex(pname, prof, blk)
	if err != nil {
		logger.Errorf("humanizer: %v, using the previous or built in values", err)
	}
	seed := uint64(b.Get("SEED").MustInt64(0))
	rt.eng = hz_new_engine(seed, params, self, nil)
	rt.wm = hz_new_wheel_motion(params)
	if params.Land.Scale > 0 {
		rt.land = hz_new_lander(seed, params.Land)
	}
	if len(legacy) > 0 {
		logger.Warnf("humanizer: %v no longer do anything, TOUCH_MAJOR now follows the frame model measured from the real log (see TOUCH_MAJOR_LEVEL)", legacy)
	}
	if b.Get("DEBUG_MAJOR").MustBool(true) {
		hz_stats_once.Do(func() {
			go func(axis float64) { // every 2 s: what the writer really sent per slot, only while touches are sent
				for {
					select {
					case <-global_close_signal:
						return
					case <-time.After(2 * time.Second):
						for _, l := range hz_stats.drain(axis) {
							logger.Info(l)
						}
					}
				}
			}(params.MajorAxisMax)
		})
	}
	if prev != nil {
		rt.eng.inherit(prev.eng) // session clock and rng survive a hot reload; parameters are never mutated in place
	}
	hz_attrs.Store(hz_new_slot_attrs(uint64(time.Now().UnixNano()), params))
	rt.eng.misclick_enabled = rt.misclick
	ds := b.Get("DRIFT_SCALE")
	rt.eng.set_scales(ds.Get("CLICK").MustFloat64(1), ds.Get("PRESS").MustFloat64(1), ds.Get("WHEEL").MustFloat64(1), ds.Get("DRAG").MustFloat64(1))
	self.hz.Store(rt)
	if b.Get("FORENSIC").MustBool(true) {
		if path, err := hz_fx.start(filepath.Dir(mapper_path), b.Get("FORENSIC_MAX_MB").MustInt(80)); err != nil {
			logger.Errorf("forensic log: %v", err)
		} else {
			logger.Infof("forensic log: %s (wheel and touch down/up only, CLOCK_MONOTONIC like getevent -t)", path)
		}
	}
	hz_fx.note("cfg", -1, self.wheel_init_x, self.wheel_init_y, fmt.Sprintf("wheel_range=%d shift_range=%d screen=%dx%d settle_ms=%.0f return_ms=%.0f rise_tau_ms=%.0f tail_ms=%.0f tail_mix=%.2f frame_hz=%.1f subpx=%d land_spread=%.2f lift_carry=%.2f reach_jitter=%.2f path_scale=%.2f path_lean=%.1f land_scale=%.2f land_sd=%.1f glide=%d grace_ms=%.0f..%.0f", self.wheel_range, self.wheel_shift_range, self.rel_screen_x, self.rel_screen_y, params.WheelSettleMs, params.WheelReturnMs, params.WheelRiseTauMs, params.WheelTailMs, params.WheelTailMix, params.WheelFrameHz, b2i(params.WheelSubpx), params.WheelLandSpread, params.ReleaseCarry, params.WheelReachJitter, params.WheelPathScale, params.WheelPathLean, params.Land.Scale, params.Land.SdX, b2i(params.ReleaseGlide), params.GraceMin, params.GraceMax))
	logger.Infof("humanizer wheel: rise lag=%.0f ms + tail %.0f ms x%.2f (0 = off) frame rate=%.0f Hz (0 = off) spring settle=%.0f ms return=%.0f ms release grace=%.0f..%.0f ms (mean %.0f, 0 = off) release glide=%v", params.WheelRiseTauMs, params.WheelTailMs, params.WheelTailMix, params.WheelFrameHz, params.WheelSettleMs, params.WheelReturnMs, params.GraceMin, params.GraceMax, params.GraceMean, params.ReleaseGlide)
	logger.Infof("humanizer on: profile=%v misclick=%v floor=%v hold=%v wheel=%v touch_profile=%v touch_major axis max=%v frame=%.2f ms level click=%.1f press=%.1f wheel=%.1f", pname, rt.misclick, rt.floor, rt.hold, rt.wheel, used, params.MajorAxisMax, params.TickMs, params.Click.Level.Mean, params.Press.Level.Mean, params.Wheel.Level.Mean)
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

func (self *TouchHandler) send_touch_control_pack_ex(action int8, id, x, y, major int32) {
	self.touch_control_func(touch_control_pack{
		action: action, id: id, x: x, y: y,
		screen_x: self.screen_x, screen_y: self.screen_y,
		major: major,
	})
}

func (self *TouchHandler) hz_require(x, y float64, major int32) int32 {
	self.touch_control_lock.Lock()
	defer self.touch_control_lock.Unlock()
	for i, v := range self.allocated_id {
		if !v {
			self.allocated_id[i] = true
			sx, sy := self.hz_scaled(x, y)
			self.send_touch_control_pack_ex(TouchActionRequire, int32(i), sx, sy, major)
			if hz_fx.enabled() {
				hz_fx.note("down", int32(i), int32(x), int32(y), "engine")
			}
			return int32(i)
		}
	}
	return -1
}

func (self *TouchHandler) hz_move(id int32, x, y float64, major int32) {
	self.touch_control_lock.Lock()
	defer self.touch_control_lock.Unlock()
	if id != -1 && self.allocated_id[id] {
		sx, sy := self.hz_scaled(x, y)
		self.send_touch_control_pack_ex(TouchActionMove, id, sx, sy, major)
		if hz_fx.enabled() {
			hz_fx.note("mv", id, int32(x), int32(y), "engine")
		}
	}
}

func (self *TouchHandler) hz_release(id int32) { self.touch_release(id) }

// tap_sync injects one tap and returns when it is finished. With the
// humanizer on it uses the sampled model, otherwise the old 8ms tap.
// click=true allows the floor and decoy rules (plain CLICK keys only).
// land_xy is the landing point of a touch down on the button key whose centre is at cx, cy: with the humanizer
// on, the measured heavy tailed and correlated offset; otherwise the legacy uniform one.
func (self *TouchHandler) land_xy(key string, cx, cy float64) (int32, int32) {
	if rt := self.hz.Load(); rt != nil && rt.land != nil {
		dx, dy := rt.land.offset(key)
		return int32(math.Round(cx + dx)), int32(math.Round(cy + dy))
	}
	return int32(cx) + rand_offset(), int32(cy) + rand_offset()
}

func (self *TouchHandler) tap_sync(key string, x, y int32, click bool) {
	if rt := self.hz.Load(); rt != nil {
		rt.eng.tap(key, float64(x), float64(y), hz_tap_opts{floor: click && rt.floor, misclick: click && rt.misclick})
		return
	}
	self.tap_legacy(x, y)
}

// touch_require_f puts a touch down at a fractional pixel position.
func (self *TouchHandler) touch_require_f(x, y float64) int32 {
	self.touch_control_lock.Lock()
	defer self.touch_control_lock.Unlock()
	for i, v := range self.allocated_id {
		if !v {
			self.allocated_id[i] = true
			sx, sy := self.hz_scaled(x, y)
			self.send_touch_control_pack(TouchActionRequire, int32(i), sx, sy)
			if hz_fx.enabled() {
				hz_fx.note("down", int32(i), int32(x), int32(y), "")
			}
			return int32(i)
		}
	}
	return -1
}

// touch_move_f moves a touch to a fractional pixel position (TOUCH_MAJOR as the touch has it).
func (self *TouchHandler) touch_move_f(id int32, x, y float64) {
	self.touch_control_lock.Lock()
	defer self.touch_control_lock.Unlock()
	if id != -1 && self.allocated_id[id] {
		sx, sy := self.hz_scaled(x, y)
		self.send_touch_control_pack(TouchActionMove, id, sx, sy)
	}
}

// hz_track_send puts one frame of a tracked touch on the writer.
func (self *TouchHandler) hz_track_send(action int8, id int32, sx, sy, major int32) {
	self.touch_control_lock.Lock()
	defer self.touch_control_lock.Unlock()
	self.send_touch_control_pack_ex(action, id, sx, sy, major)
	if hz_fx.enabled() {
		switch action {
		case TouchActionRequire:
			hz_fx.note("down", id, sx, sy, "tracked")
		case TouchActionRelease:
			hz_fx.note("up", id, 0, 0, "tracked")
		}
	}
}

// hz_track_done frees the slot of a tracked touch after its last frame.
func (self *TouchHandler) hz_track_done(id int32) {
	self.touch_control_lock.Lock()
	defer self.touch_control_lock.Unlock()
	delete(self.trk, id)
	if id >= 0 && int(id) < len(self.allocated_id) {
		self.allocated_id[id] = false
	}
}

func (self *TouchHandler) hz_track_scale() (float64, float64) {
	return 0x7ffffffe / float64(self.rel_screen_x), 0x7ffffffe / float64(self.rel_screen_y)
}

// touch_require_t puts a touch down at the scaled point sx, sy. With the humanizer on it is a tracked touch
// (see hz_track.go): kind hz_drag for the mouse look view, hz_press for the pointer, which also lands with the
// pointer share of the measured landing spread. Anything else is the plain touch_require.
func (self *TouchHandler) touch_require_t(sx, sy int32, kind int) int32 {
	rt := self.hz.Load()
	if rt == nil || !rt.track {
		return self.touch_require(sx, sy, false)
	}
	var ox, oy float64
	if kind == hz_press && rt.land != nil {
		ox, oy = rt.land.offset("POINTER")
		k := rt.land.p.PointerScale
		ox, oy = ox*k, oy*k
	}
	self.touch_control_lock.Lock()
	defer self.touch_control_lock.Unlock()
	for i, v := range self.allocated_id {
		if !v {
			self.allocated_id[i] = true
			if self.trk == nil {
				self.trk = map[int32]*hz_tracked{}
			}
			self.trk[int32(i)] = rt.eng.track(self, int32(i), sx, sy, kind, ox, oy, kind == hz_press)
			return int32(i)
		}
	}
	return -1
}
