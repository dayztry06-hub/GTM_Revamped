package main

import (
	"encoding/json"
	"fmt"
	"os"
)

// hz_level_stats is one block of a slot aware touch profile.
type hz_level_stats struct {
	Count int                `json:"count"`
	Level map[string]float64 `json:"touch_major_level"`
}

// hz_profile_file mirrors the parts of a touch profile the humanizer reads.
// Only profiles marked "schema": "slots-1" are used, those are written by
// tools/extract_touch_profile_slots.py. The older extract_touch_profile.py
// reads one finger at a time and mixes up concurrent contacts (the capture it
// was run on has up to 5 fingers down at once), so its numbers are not used.
type hz_profile_file struct {
	Meta struct {
		Schema string `json:"schema"`
	} `json:"meta"`
	Taps  hz_level_stats     `json:"taps_under_150ms"`
	Short hz_level_stats     `json:"short_holds_150_500ms"`
	Long  hz_level_stats     `json:"long_holds_over_500ms"`
	TapMs map[string]float64 `json:"tap_duration_ms"`
	Gap   map[string]float64 `json:"inter_touch_gap_ms"`
}

func hz_load_profile_file(path string) (*hz_profile_file, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f := &hz_profile_file{}
	if err := json.Unmarshal(raw, f); err != nil {
		return nil, err
	}
	return f, nil
}

func (s hz_level_stats) window() (hz_range, float64, bool) {
	m, sd, lo, hi := s.Level["mean"], s.Level["sd"], s.Level["min"], s.Level["max"]
	if s.Count < 15 || m <= 0 || sd <= 0 || lo < 1 || hi <= lo || m < lo || m > hi {
		return hz_range{}, 0, false
	}
	return hz_range{lo, hi, m}, sd, true
}

// hz_apply_profile overlays measured statistics on p and returns what it used.
func hz_apply_profile(p *hz_params, f *hz_profile_file) []string {
	var used []string
	if f.Meta.Schema != "slots-1" {
		return nil
	}
	if r, sd, ok := f.Taps.window(); ok {
		p.Click.Level, p.Click.LevelSd = r, sd
		used = append(used, "CLICK level")
	}
	if r, sd, ok := f.Short.window(); ok {
		p.Press.Level, p.Press.LevelSd = r, sd
		used = append(used, "PRESS level")
	}
	if r, sd, ok := f.Long.window(); ok {
		p.Wheel.Level, p.Wheel.LevelSd = r, sd
		p.Drag.Level, p.Drag.LevelSd = r, sd
		used = append(used, "WHEEL/DRAG level")
	}
	// taps are right skewed (real p5/p50/p95 66/83/116 ms): the median and the
	// interquartile range describe the bulk, the mean would shift it a frame up
	d := f.TapMs
	if d["p50"] > 0 && d["p75"] > d["p25"] {
		p.TapMean, p.TapSd = d["p50"], (d["p75"]-d["p25"])/1.349
		if d["min"] >= 30 && d["max"] <= 150 && d["max"] > d["min"] {
			p.TapMin, p.TapMax = d["min"], d["max"] // no real tap is shorter than 8 frames
		}
		used = append(used, "tap duration")
	}
	g := f.Gap
	if g["p50"] > 0 && g["p95"] > g["p50"] && g["min"] > 0 {
		p.GapEnabled, p.GapMin, p.GapP50, p.GapP95 = true, g["min"], g["p50"], g["p95"]
		used = append(used, "inter tap gap")
	}
	return used
}

func hz_num(m map[string]any, k string) (float64, bool) {
	v, ok := m[k].(float64)
	return v, ok
}

func hz_sub(m map[string]any, k string) map[string]any {
	s, _ := m[k].(map[string]any)
	return s
}

func hz_set(dst *float64, m map[string]any, k string) {
	if v, ok := hz_num(m, k); ok {
		*dst = v
	}
}

func hz_set_level(dst *hz_class, m map[string]any) {
	if m == nil {
		return
	}
	hz_set(&dst.Level.Min, m, "min")
	hz_set(&dst.Level.Max, m, "max")
	hz_set(&dst.Level.Mean, m, "mean")
	hz_set(&dst.LevelSd, m, "sd")
}

// hz_apply_config overlays the HUMANIZE block (decoded JSON) on p:
// TOUCH_SIGNATURE, TAP_DURATION_MS and INTER_TAP_GAP_MS.
func hz_apply_config(p *hz_params, b map[string]any, legacy *[]string) {
	if ts := hz_sub(b, "TOUCH_SIGNATURE"); ts != nil {
		hz_set(&p.TickMs, ts, "TOUCH_MAJOR_FRAME_MS")
		hz_set(&p.MajorRevert, ts, "TOUCH_MAJOR_REVERT")
		hz_set(&p.MajorWanderSd, ts, "TOUCH_MAJOR_WANDER_SD")
		if lv := hz_sub(ts, "TOUCH_MAJOR_LEVEL"); lv != nil {
			hz_set_level(&p.Click, hz_sub(lv, "CLICK"))
			hz_set_level(&p.Press, hz_sub(lv, "PRESS"))
			hz_set_level(&p.Wheel, hz_sub(lv, "WHEEL"))
			hz_set_level(&p.Drag, hz_sub(lv, "DRAG"))
		}
		for _, old := range []string{"TOUCH_MAJOR_RAMP_UP_MS", "TOUCH_MAJOR_RAMP_DOWN_MS", "TOUCH_MAJOR_HOLD_STDEV", "TOUCH_MAJOR_HOLD_STEP_MS", "TOUCH_MAJOR_PEAK"} {
			if _, ok := ts[old]; ok {
				*legacy = append(*legacy, old)
			}
		}
	}
	if t := hz_sub(b, "TAP_DURATION_MS"); t != nil {
		hz_set(&p.TapMin, t, "min")
		hz_set(&p.TapMean, t, "mean")
		hz_set(&p.TapMax, t, "max")
		hz_set(&p.TapSd, t, "sigma")
		hz_set(&p.TapTailP, t, "tail_p")
		hz_set(&p.TapTailMed, t, "tail_median")
		hz_set(&p.TapTailSd, t, "tail_sigma")
		hz_set(&p.TapTailMax, t, "tail_max")
	}
	if ld := hz_sub(b, "LANDING"); ld != nil {
		hz_set(&p.Land.Scale, ld, "SCALE")
		hz_set(&p.Land.SdX, ld, "SD_X")
		hz_set(&p.Land.Aspect, ld, "ASPECT")
		hz_set(&p.Land.Tail, ld, "TAIL")
		hz_set(&p.Land.TailMul, ld, "TAIL_MUL")
		hz_set(&p.Land.Cap, ld, "CAP")
		hz_set(&p.Land.Rho, ld, "RHO")
		hz_set(&p.Land.PointerScale, ld, "POINTER_SCALE")
	}
	if sc := hz_sub(b, "SCROLL"); sc != nil {
		hz_set(&p.Scroll.CollectMs, sc, "COLLECT_MS")
		hz_set(&p.Scroll.SpeedScale, sc, "SPEED_SCALE")
		hz_set(&p.Scroll.GapMed, sc, "GAP_MS")
		hz_set(&p.Scroll.ChainMs, sc, "CHAIN_MS")
		hz_set(&p.Scroll.StartSdX, sc, "START_SD_X")
		hz_set(&p.Scroll.DSd, sc, "DIST_SD")
		hz_set(&p.Scroll.MaxPx, sc, "MAX_PX")
		if a, ok := sc["NOTCH_PX"].([]any); ok && len(a) == len(p.Scroll.NotchPx) {
			for i, v := range a {
				if f, ok := hz_num(map[string]any{"v": v}, "v"); ok {
					p.Scroll.NotchPx[i] = f
				}
			}
		}
	}
	if wm := hz_sub(b, "WHEEL_MOTION"); wm != nil {
		hz_set(&p.WheelSettleMs, wm, "SETTLE_MS")
		hz_set(&p.WheelReturnMs, wm, "RETURN_MS")
		hz_set(&p.WheelRiseTauMs, wm, "RISE_TAU_MS")
		hz_set(&p.WheelTailMs, wm, "RISE_TAIL_MS")
		hz_set(&p.WheelTailMix, wm, "RISE_TAIL_MIX")
		hz_set(&p.WheelFrameHz, wm, "FRAME_HZ")
		hz_set(&p.WheelLandDwell, wm, "LAND_DWELL_SCALE")
		if v, ok := wm["RELEASE_FALL"].(bool); ok {
			p.ReleaseFall = v
		}
		if v, ok := wm["SUBPIXEL"].(bool); ok {
			p.WheelSubpx = v
		}
		hz_set(&p.WheelLandSpread, wm, "LAND_SPREAD")
		hz_set(&p.ReleaseCarry, wm, "LIFT_CARRY")
		hz_set(&p.WheelReachJitter, wm, "REACH_JITTER")
		hz_set(&p.WheelPathScale, wm, "PATH_SCALE")
		hz_set(&p.WheelPathLean, wm, "PATH_LEAN_DEG")
		if s, ok := wm["RELEASE"].(string); ok {
			p.ReleaseGlide = s == "glide"
		}
		if g := hz_sub(wm, "RELEASE_GRACE_MS"); g != nil {
			hz_set(&p.GraceMin, g, "min")
			hz_set(&p.GraceMean, g, "mean")
			hz_set(&p.GraceMax, g, "max")
			hz_set(&p.GraceSd, g, "sd")
		}
	}
	if g := hz_sub(b, "INTER_TAP_GAP_MS"); g != nil {
		p.GapEnabled = true
		hz_set(&p.GapMin, g, "min")
		hz_set(&p.GapP50, g, "p50")
		hz_set(&p.GapP95, g, "p95")
	}
}

// hz_check rejects parameter sets the generator cannot honour. It runs after
// every overlay, so a typo in a config file fails loudly instead of producing
// out of range TOUCH_MAJOR or a zero length tap.
func hz_check(p *hz_params) error {
	if p.MajorAxisMax < 2 {
		return fmt.Errorf("TOUCH_MAJOR axis max %v", p.MajorAxisMax)
	}
	for name, c := range map[string]hz_class{"CLICK": p.Click, "PRESS": p.Press, "WHEEL": p.Wheel, "DRAG": p.Drag} {
		r := c.Level
		if r.Min < 1 || r.Max > p.MajorAxisMax || r.Min >= r.Max || r.Mean < r.Min || r.Mean > r.Max || c.LevelSd <= 0 {
			return fmt.Errorf("TOUCH_MAJOR_LEVEL.%s min %v mean %v max %v sd %v outside 1..%v", name, r.Min, r.Mean, r.Max, c.LevelSd, p.MajorAxisMax)
		}
	}
	if p.TickMs < 4 || p.TickMs > 40 || p.MajorRevert < 0 || p.MajorRevert > 2 || p.MajorWanderSd < 0 {
		return fmt.Errorf("TOUCH_SIGNATURE: frame %v ms revert %v wander sd %v", p.TickMs, p.MajorRevert, p.MajorWanderSd)
	}
	if p.TapTailP < 0 || p.TapTailP > 0.3 || (p.TapTailP > 0 && (p.TapTailMed <= p.TapMax || p.TapTailSd <= 0 || p.TapTailMax <= p.TapTailMed)) {
		return fmt.Errorf("TAP_DURATION_MS tail_p %v (0..0.3) tail_median %v (above max) tail_sigma %v tail_max %v", p.TapTailP, p.TapTailMed, p.TapTailSd, p.TapTailMax)
	}
	if p.TapMin < 10 || p.TapMax <= p.TapMin || p.TapMean < p.TapMin || p.TapMean > p.TapMax || p.TapSd <= 0 {
		return fmt.Errorf("TAP_DURATION_MS min %v mean %v max %v sigma %v", p.TapMin, p.TapMean, p.TapMax, p.TapSd)
	}
	if p.Land.Scale < 0 || p.Land.Scale > 2 || p.Land.SdX < 0 || p.Land.SdX > 40 || p.Land.Aspect < 0.3 || p.Land.Aspect > 2 || p.Land.Tail < 0 || p.Land.Tail > 0.9 || p.Land.TailMul < 1 || p.Land.TailMul > 3 || p.Land.Cap < 0 || p.Land.Cap > 150 || p.Land.Rho < 0 || p.Land.Rho > 0.95 || p.Land.PointerScale < 0 || p.Land.PointerScale > 2 {
		return fmt.Errorf("LANDING: SCALE %v (0 = legacy, up to 2) SD_X %v (0..40) ASPECT %v (0.3..2) TAIL %v (0..0.9) TAIL_MUL %v (1..3) CAP %v (0..150) RHO %v (0..0.95)", p.Land.Scale, p.Land.SdX, p.Land.Aspect, p.Land.Tail, p.Land.TailMul, p.Land.Cap, p.Land.Rho)
	}
	if sp := p.Scroll; sp.SpeedScale < 0.2 || sp.SpeedScale > 4 || sp.CollectMs < 0 || sp.CollectMs > 200 || sp.DSd < 0 || sp.DSd > 0.8 || sp.GapMed < 40 || sp.GapMed > 2000 || sp.ChainMs < 0 || sp.MaxPx < 100 || sp.MaxPx > 2000 || sp.StartSdX < 0 || sp.StartSdX > 80 {
		return fmt.Errorf("SCROLL: SPEED_SCALE %v (0.2..4) COLLECT_MS %v (0..200) DIST_SD %v (0..0.8) GAP_MS %v (40..2000) CHAIN_MS %v MAX_PX %v (100..2000) START_SD_X %v (0..80)", sp.SpeedScale, sp.CollectMs, sp.DSd, sp.GapMed, sp.ChainMs, sp.MaxPx, sp.StartSdX)
	} else {
		for i, v := range sp.NotchPx {
			if v < 20 || (i > 0 && v < sp.NotchPx[i-1]) {
				return fmt.Errorf("SCROLL: NOTCH_PX must rise from 20 px up, got %v", sp.NotchPx)
			}
		}
	}
	if p.WheelSettleMs < 15 || p.WheelSettleMs > 1500 || p.WheelReturnMs < 15 || p.WheelReturnMs > 800 {
		return fmt.Errorf("WHEEL_MOTION: SETTLE_MS %v (15..1500) RETURN_MS %v (15..800)", p.WheelSettleMs, p.WheelReturnMs)
	}
	if p.WheelRiseTauMs != 0 && (p.WheelRiseTauMs < 10 || p.WheelRiseTauMs > 600) {
		return fmt.Errorf("WHEEL_MOTION: RISE_TAU_MS %v (0 = off, or 10..600)", p.WheelRiseTauMs)
	}
	if p.WheelTailMix < 0 || p.WheelTailMix > 1 || (p.WheelTailMix > 0 && (p.WheelTailMs < 20 || p.WheelTailMs > 1500)) {
		return fmt.Errorf("WHEEL_MOTION: RISE_TAIL_MIX %v (0..1) RISE_TAIL_MS %v (20..1500)", p.WheelTailMix, p.WheelTailMs)
	}
	if p.WheelLandDwell < 0 || p.WheelLandDwell > 3 {
		return fmt.Errorf("WHEEL_MOTION: LAND_DWELL_SCALE %v (0 = off, up to 3)", p.WheelLandDwell)
	}
	if p.WheelLandSpread < 0 || p.WheelLandSpread > 1.5 || p.ReleaseCarry < 0 || p.ReleaseCarry > 2 || p.WheelReachJitter < 0 || p.WheelReachJitter > 0.1 {
		return fmt.Errorf("WHEEL_MOTION: LAND_SPREAD %v (0..1.5) LIFT_CARRY %v (0..2) REACH_JITTER %v (0..0.1)", p.WheelLandSpread, p.ReleaseCarry, p.WheelReachJitter)
	}
	if p.WheelPathScale < 0 || p.WheelPathScale > 2 || p.WheelPathLean < 0 || p.WheelPathLean > 10 {
		return fmt.Errorf("WHEEL_MOTION: PATH_SCALE %v (0 = off, up to 2) PATH_LEAN_DEG %v (0..10)", p.WheelPathScale, p.WheelPathLean)
	}
	if p.WheelFrameHz != 0 && (p.WheelFrameHz < 30 || p.WheelFrameHz > 480) {
		return fmt.Errorf("WHEEL_MOTION: FRAME_HZ %v (0 = off, or 30..480)", p.WheelFrameHz)
	}
	if p.GraceMax > 0 && (p.GraceMin < 0 || p.GraceMax <= p.GraceMin || p.GraceMean < p.GraceMin || p.GraceMean > p.GraceMax || p.GraceSd <= 0 || p.GraceMax > 3000) {
		return fmt.Errorf("WHEEL_MOTION.RELEASE_GRACE_MS min %v mean %v max %v sd %v (max 0 turns it off)", p.GraceMin, p.GraceMean, p.GraceMax, p.GraceSd)
	}
	if p.GapEnabled && (p.GapMin <= 0 || p.GapP50 <= p.GapMin || p.GapP95 <= p.GapP50) {
		return fmt.Errorf("INTER_TAP_GAP_MS min %v p50 %v p95 %v", p.GapMin, p.GapP50, p.GapP95)
	}
	return nil
}

// hz_build_params resolves defaults -> slot aware touch profile -> config
// block. prof may be nil. A bad overlay is dropped as a whole and the error
// returned beside the last good set. legacy lists config keys that no longer
// do anything.
func hz_build_params(name string, prof *hz_profile_file, cfg map[string]any) (hz_params, []string, error) {
	p, used, _, err := hz_build_params_ex(name, prof, cfg)
	return p, used, err
}

func hz_build_params_ex(name string, prof *hz_profile_file, cfg map[string]any) (hz_params, []string, []string, error) {
	p := hz_profile(name)
	var used, legacy []string
	if prof != nil {
		q := p
		u := hz_apply_profile(&q, prof)
		if err := hz_check(&q); err == nil {
			p, used = q, u
		} else {
			return p, nil, nil, fmt.Errorf("touch profile rejected: %v", err)
		}
	}
	q := p
	hz_apply_config(&q, cfg, &legacy)
	if err := hz_check(&q); err != nil {
		return p, used, legacy, fmt.Errorf("HUMANIZE block rejected: %v", err)
	}
	return q, used, legacy, nil
}
