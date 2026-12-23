package main

import (
	"encoding/json"
	"fmt"
	"os"
)

// hz_profile_stats is one block of touch_profile.json (written by
// extract_touch_profile.py from a real getevent capture).
type hz_profile_stats struct {
	Duration  map[string]float64 `json:"duration_ms"`
	MajorPeak map[string]float64 `json:"touch_major_peak"`
}

// hz_profile_file mirrors the parts of touch_profile.json the humanizer reads.
type hz_profile_file struct {
	Meta struct {
		MajorMax float64 `json:"touch_major_raw_max_observed"`
	} `json:"meta"`
	Taps  hz_profile_stats   `json:"taps_under_150ms"`
	Short hz_profile_stats   `json:"short_holds_150_500ms"`
	Long  hz_profile_stats   `json:"long_holds_over_500ms"`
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

// peak_range turns percentiles into a peak window and mean. ok is false when
// the block lacks the percentiles (too few contacts in that class).
func (s hz_profile_stats) peak_range(lo_key, hi_key string) (hz_range, bool) {
	lo, ok1 := s.MajorPeak[lo_key]
	hi, ok2 := s.MajorPeak[hi_key]
	mean, ok3 := s.MajorPeak["p50"]
	if !ok1 || !ok2 || !ok3 || lo < 1 || hi <= lo || mean < lo || mean > hi {
		return hz_range{}, false
	}
	return hz_range{lo, hi, mean}, true
}

// hz_apply_profile overlays measured statistics on p. Windows are the
// interquartile or p25..p95 span, not the observed extremes, so a single odd
// contact does not widen what the generator may draw. Blocks that are missing
// or implausible are skipped.
//
//	CLICK = taps p25..p95 | PRESS = short holds p25..p95 | WHEEL, DRAG = long holds p25..p75
func hz_apply_profile(p *hz_params, f *hz_profile_file) []string {
	var used []string
	// meta.touch_major_raw_max_observed is the largest value seen in the capture,
	// not the axis declaration, so it does not change MajorAxisMax.
	if r, ok := f.Taps.peak_range("p25", "p95"); ok {
		p.Click.Peak = r
		used = append(used, "CLICK peak")
	}
	if r, ok := f.Short.peak_range("p25", "p95"); ok {
		p.Press.Peak = r
		used = append(used, "PRESS peak")
	}
	if r, ok := f.Long.peak_range("p25", "p75"); ok {
		p.Wheel.Peak, p.Drag.Peak = r, r
		used = append(used, "WHEEL/DRAG peak")
	}
	d := f.Taps.Duration
	if p50, ok := d["p50"]; ok && d["p75"] > d["p25"] && p50 > 0 {
		p.TapMean = p50
		p.TapSd = (d["p75"] - d["p25"]) / 1.349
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

func hz_set_range(dst *hz_range, m map[string]any) {
	if m == nil {
		return
	}
	hz_set(&dst.Min, m, "min")
	hz_set(&dst.Max, m, "max")
	hz_set(&dst.Mean, m, "mean")
}

// hz_apply_config overlays the HUMANIZE block (decoded JSON) on p:
// TOUCH_SIGNATURE, TAP_DURATION_MS and INTER_TAP_GAP_MS.
func hz_apply_config(p *hz_params, b map[string]any) {
	if ts := hz_sub(b, "TOUCH_SIGNATURE"); ts != nil {
		hz_set(&p.MajorRampUpMs, ts, "TOUCH_MAJOR_RAMP_UP_MS")
		hz_set(&p.MajorRampDownMs, ts, "TOUCH_MAJOR_RAMP_DOWN_MS")
		hz_set(&p.TickMs, ts, "TOUCH_MAJOR_FRAME_MS")
		hz_set(&p.MajorHoldSd, ts, "TOUCH_MAJOR_HOLD_STDEV")
		hz_set(&p.MajorHoldStepMs, ts, "TOUCH_MAJOR_HOLD_STEP_MS")
		if pk := hz_sub(ts, "TOUCH_MAJOR_PEAK"); pk != nil {
			hz_set_range(&p.Click.Peak, hz_sub(pk, "CLICK"))
			hz_set_range(&p.Press.Peak, hz_sub(pk, "PRESS"))
			hz_set_range(&p.Wheel.Peak, hz_sub(pk, "WHEEL"))
			hz_set_range(&p.Drag.Peak, hz_sub(pk, "DRAG"))
		}
	}
	if t := hz_sub(b, "TAP_DURATION_MS"); t != nil {
		hz_set(&p.TapMin, t, "min")
		hz_set(&p.TapMean, t, "mean")
		hz_set(&p.TapMax, t, "max")
		hz_set(&p.TapSd, t, "sigma")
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
		r := c.Peak
		if r.Min < 1 || r.Max > p.MajorAxisMax || r.Min >= r.Max || r.Mean < r.Min || r.Mean > r.Max {
			return fmt.Errorf("TOUCH_MAJOR_PEAK.%s min %v mean %v max %v outside 1..%v", name, r.Min, r.Mean, r.Max, p.MajorAxisMax)
		}
	}
	if p.MajorRampUpMs < 1 || p.MajorRampDownMs < 1 || p.TickMs < 2 || p.MajorHoldStepMs < 4 || p.MajorHoldSd < 0 {
		return fmt.Errorf("TOUCH_SIGNATURE timing: ramp up %v down %v frame %v hold step %v sd %v", p.MajorRampUpMs, p.MajorRampDownMs, p.TickMs, p.MajorHoldStepMs, p.MajorHoldSd)
	}
	if p.TapMin < 10 || p.TapMax <= p.TapMin || p.TapMean < p.TapMin || p.TapMean > p.TapMax || p.TapSd <= 0 {
		return fmt.Errorf("TAP_DURATION_MS min %v mean %v max %v sigma %v", p.TapMin, p.TapMean, p.TapMax, p.TapSd)
	}
	if p.GapEnabled && (p.GapMin <= 0 || p.GapP50 <= p.GapMin || p.GapP95 <= p.GapP50) {
		return fmt.Errorf("INTER_TAP_GAP_MS min %v p50 %v p95 %v", p.GapMin, p.GapP50, p.GapP95)
	}
	return nil
}

// hz_build_params resolves defaults -> touch_profile.json -> config block.
// prof may be nil. A bad overlay is dropped as a whole and the error returned
// beside the last good set.
func hz_build_params(name string, prof *hz_profile_file, cfg map[string]any) (hz_params, []string, error) {
	p := hz_profile(name)
	var used []string
	if prof != nil {
		q := p
		u := hz_apply_profile(&q, prof)
		if err := hz_check(&q); err == nil {
			p, used = q, u
		} else {
			return p, nil, fmt.Errorf("touch_profile.json rejected: %v", err)
		}
	}
	q := p
	hz_apply_config(&q, cfg)
	if err := hz_check(&q); err != nil {
		return p, used, fmt.Errorf("HUMANIZE block rejected: %v", err)
	}
	return q, used, nil
}
