#!/usr/bin/env python3
"""Slot aware touch profile from `getevent -lt /dev/input/eventN`.

extract_touch_profile.py reads one finger at a time. A capture of real play has
several fingers down at once (5 at most in the one this was written for), and
their TOUCH_MAJOR values end up in one stream, so peaks and plateaus mix. This
tool follows ABS_MT_SLOT and writes touch_profile.json (schema slots-1) for the
humanizer:

  touch_major_level  per contact, the mean of the hold frames (the two rising
                     frames and the four falling ones are left out)
  tap_duration_ms    down to up of contacts under 150 ms
  inter_touch_gap_ms release to the next down, contacts that do not overlap

usage: extract_touch_profile_slots.py getevent.log [out.json]
"""
import json
import re
import statistics
import sys

LINE = re.compile(r'^\[\s*(\d+\.\d+)\]\s+(\S+)\s+(\S+)\s+(\S+)')
UP, DOWN = 2, 4  # rising and falling frames around the hold


def load(path):
    slot, active, done, pend = 0, {}, [], {}

    def flush(ts):
        for s, u in pend.items():
            if u.get('tid', -2) >= 0:
                active[s] = {'t0': ts, 'fr': []}
            c = active.get(s)
            if c is None:
                continue
            c['fr'].append((ts, dict(u)))
            if u.get('tid') == -1:
                c['t1'] = ts
                done.append(c)
                del active[s]
        pend.clear()

    for line in open(path):
        m = LINE.match(line)
        if not m:
            continue
        ts, typ, code, val = m.groups()
        ts = float(ts)
        if typ == 'EV_SYN' and code == 'SYN_REPORT':
            flush(ts)
        elif code == 'ABS_MT_SLOT':
            slot = int(val, 16)
        else:
            u = pend.setdefault(slot, {})
            if code == 'ABS_MT_TRACKING_ID':
                x = int(val, 16)
                u['tid'] = -1 if x >= 0x80000000 else x
            elif code == 'ABS_MT_TOUCH_MAJOR':
                u['maj'] = int(val, 16)
    return done


def pct(xs, q):
    xs = sorted(xs)
    if not xs:
        return 0.0
    k = (len(xs) - 1) * q
    f = int(k)
    c = min(f + 1, len(xs) - 1)
    return xs[f] + (xs[c] - xs[f]) * (k - f)


def stats(xs, keys=('p5', 'p25', 'p50', 'p75', 'p95')):
    if not xs:
        return {}
    d = {'min': min(xs), 'max': max(xs), 'mean': statistics.fmean(xs),
         'sd': statistics.pstdev(xs)}
    for k in keys:
        d[k] = pct(xs, int(k[1:]) / 100)
    return {k: round(v, 3) for k, v in d.items()}


def main():
    if len(sys.argv) < 2:
        sys.exit(__doc__)
    cs = load(sys.argv[1])
    cs.sort(key=lambda c: c['t0'])
    classes = {'taps_under_150ms': [], 'short_holds_150_500ms': [], 'long_holds_over_500ms': []}
    durs = {k: [] for k in classes}
    for c in cs:
        d = (c['t1'] - c['t0']) * 1000
        key = 'taps_under_150ms' if d < 150 else 'short_holds_150_500ms' if d <= 500 else 'long_holds_over_500ms'
        maj = [u['maj'] for _, u in c['fr'] if 'maj' in u]
        hold = maj[UP:len(maj) - DOWN - 1]
        if len(hold) < 2:
            continue
        classes[key].append(statistics.fmean(hold))
        durs[key].append(d)
    gaps, prev_end = [], None
    for c in cs:
        if prev_end is not None and c['t0'] > prev_end:
            gaps.append((c['t0'] - prev_end) * 1000)
        prev_end = max(prev_end or 0, c['t1'])
    out = {'meta': {'schema': 'slots-1', 'total_contacts': len(cs),
                    'source': sys.argv[1]}}
    for k, v in classes.items():
        out[k] = {'count': len(v), 'touch_major_level': stats(v),
                  'duration_ms': stats(durs[k])}
    out['tap_duration_ms'] = stats(durs['taps_under_150ms'])
    out['inter_touch_gap_ms'] = stats(gaps)
    dst = sys.argv[2] if len(sys.argv) > 2 else 'touch_profile.json'
    json.dump(out, open(dst, 'w'), indent=1)
    print(json.dumps(out, indent=1))


if __name__ == '__main__':
    main()
