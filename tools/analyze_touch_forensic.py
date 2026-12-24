#!/usr/bin/env python3
"""Reads a touch forensic capture (tools/capture_touch_forensic.sh) and measures how the
stick and the buttons behave: rise and settle curves, hold wander, lifts, landings, strafe
cycles, reversals, circles, stop and go, taps, long presses, TOUCH_MAJOR, frame cadence,
concurrency, and (mapper captures) the latency from key to panel.

    python3 analyze_touch_forensic.py touch_forensic_real_x.log
    python3 analyze_touch_forensic.py touch_forensic_mapper_x.log --mapper-csv forensic_mapper_x.csv
    python3 analyze_touch_forensic.py mapper.log --compare real.log      (side by side table)
    python3 analyze_touch_forensic.py real.log --calib calib.json        (every number as json)

The capture is a getevent -lt log of the touch panel, one block per phase. The same tool reads
a capture of a real thumb and one of the mapper (the kernel module puts mapper touches on the
panel too). Standard library only.
"""
import argparse, bisect, gzip, json, math, re, statistics as st, sys

EV = re.compile(r'\[\s*([\d.]+)\]\s+(?:/dev/input/event\d+:\s+)?(EV_\w+)\s+(\w+)\s+([0-9a-fA-F]+)')
PRESS_PHASES = ('taps', 'tap', 'press', 'hold')


# ------------------------------------------------------------------ small helpers
def s32(h):
    v = int(h, 16)
    return v - (1 << 32) if v & 0x80000000 else v


def pct(a, q):
    a = sorted(a)
    if not a:
        return float('nan')
    k = q * (len(a) - 1)
    lo = int(math.floor(k))
    hi = min(len(a) - 1, lo + 1)
    return a[lo] + (a[hi] - a[lo]) * (k - lo)


def sd(a):
    return st.pstdev(a) if len(a) > 1 else 0.0


def mean(a):
    return sum(a) / len(a) if a else float('nan')


def clean(a):
    return [x for x in a if x is not None and not (isinstance(x, float) and math.isnan(x))]


def fmt(a, unit='', n=1):
    a = clean(a)
    if not a:
        return 'n/a'
    return 'p10 %.*f  p50 %.*f  p90 %.*f  max %.*f%s (n=%d)' % (n, pct(a, .1), n, pct(a, .5), n, pct(a, .9), n, max(a), unit, len(a))


def p50(a):
    a = clean(a)
    return pct(a, .5) if a else None


def f1(v, n=0):
    return 'n/a' if v is None else '%.*f' % (n, v)


def lag1(a):
    if len(a) < 6:
        return None
    m = mean(a)
    num = sum((a[i] - m) * (a[i - 1] - m) for i in range(1, len(a)))
    den = sum((v - m) ** 2 for v in a)
    return num / den if den else None


def corr(a, b):
    n = min(len(a), len(b))
    if n < 8:
        return None
    a, b = a[:n], b[:n]
    ma, mb = mean(a), mean(b)
    num = sum((x - ma) * (y - mb) for x, y in zip(a, b))
    den = math.sqrt(sum((x - ma) ** 2 for x in a) * sum((y - mb) ** 2 for y in b))
    return num / den if den else None


# ------------------------------------------------------------------ reading
def read_capture(path):
    hdr, axes, phases, cur, sect = {}, [], [], None, None
    op = gzip.open if path.endswith('.gz') else open
    with op(path, 'rt', errors='replace') as f:
        for line in f:
            line = line.rstrip('\n')
            if line.startswith('### HEADER'):
                sect = 'h'
            elif line.startswith('### AXES'):
                sect = 'a'
            elif line.startswith('### ENV'):
                sect = 'e'
                hdr['_env'] = []
            elif sect == 'e' and line.startswith('### PHASE'):
                pass
            elif line.startswith('### PHASE'):
                parts = line.split(None, 2)
                cur = {'name': parts[2].strip() if len(parts) > 2 else 'phase', 'lines': []}
                phases.append(cur)
                sect = 'p'
            elif sect == 'h' and '=' in line:
                k, v = line.split('=', 1)
                hdr[k.strip()] = v.strip()
            elif sect == 'a':
                axes.append(line)
            elif sect == 'e':
                hdr['_env'].append(line)
            elif sect == 'p':
                cur['lines'].append(line)
            elif sect is None and EV.search(line):  # a bare getevent log
                if cur is None:
                    cur = {'name': 'all', 'lines': []}
                    phases.append(cur)
                cur['lines'].append(line)
    return hdr, axes, phases


class Panel:
    """raw panel units to screen pixels (landscape surface)"""

    def __init__(self, hdr, rotation=None):
        self.xr = float(hdr.get('x_max', 16000)) + 1
        self.yr = float(hdr.get('y_max', 25600)) + 1
        try:
            w, h = [float(v) for v in hdr.get('display', '2560x1600').lower().split('x')]
        except ValueError:
            w, h = 2560.0, 1600.0
        self.wn, self.hn = min(w, h), max(w, h)
        try:
            self.rot = rotation if rotation is not None else int(float(hdr.get('rotation', 1)))
        except ValueError:
            self.rot = 1

    def px(self, X, Y, rot=None):
        r = self.rot if rot is None else rot
        xs, ys = self.wn / self.xr, self.hn / self.yr
        if r == 0:
            return X * xs, Y * ys
        if r == 1:
            return Y * ys, (self.xr - 1 - X) * xs
        if r == 2:
            return (self.xr - 1 - X) * xs, (self.yr - 1 - Y) * ys
        return (self.yr - 1 - Y) * ys, X * xs


def parse_contacts(lines):
    """slot aware contacts and the SYN times. frame = (t, X, Y, major, pressure)"""
    slot, active, done, pend, last, syn = 0, {}, [], {}, {}, []
    for line in lines:
        m = EV.search(line)
        if not m:
            continue
        ts, typ, code, val = float(m.group(1)), m.group(2), m.group(3), m.group(4)
        if typ == 'EV_ABS':
            v = s32(val)
            if code == 'ABS_MT_SLOT':
                slot = v
            elif code == 'ABS_MT_TRACKING_ID':
                if v == -1:
                    c = active.pop(slot, None)
                    if c:
                        c['end'] = ts
                        done.append(c)
                else:
                    active[slot] = {'start': ts, 'frames': [], 'slot': slot}
                    last[slot] = {}
            elif code in ('ABS_MT_POSITION_X', 'ABS_MT_POSITION_Y', 'ABS_MT_TOUCH_MAJOR', 'ABS_MT_PRESSURE'):
                pend.setdefault(slot, {})[code] = v
        elif typ == 'EV_SYN' and code == 'SYN_REPORT':
            syn.append(ts)
            for sl, d in pend.items():
                c = active.get(sl)
                if c is None:
                    continue
                last[sl].update(d)
                L = last[sl]
                if 'ABS_MT_POSITION_X' in L and 'ABS_MT_POSITION_Y' in L:
                    c['frames'].append((ts, L['ABS_MT_POSITION_X'], L['ABS_MT_POSITION_Y'], L.get('ABS_MT_TOUCH_MAJOR', 0), L.get('ABS_MT_PRESSURE', 0)))
            pend = {}
    for c in active.values():
        if c['frames']:
            c['end'] = c['frames'][-1][0]
            c['open'] = True
            done.append(c)
    done.sort(key=lambda c: c['start'])
    return [c for c in done if len(c['frames']) >= 2], syn


def to_px(panel, c):
    """frames in pixels, t relative to the landing: (t, x, y, major, pressure)"""
    out = []
    for t, X, Y, mj, pr in c['frames']:
        x, y = panel.px(X, Y)
        out.append((t - c['start'], x, y, mj, pr))
    return out


def hold_resample(pts, dt=0.004):
    """sample and hold on a fixed grid. the kernel only reports a frame when something changed,
    so a quiet thumb makes few frames and statistics have to be weighted by time"""
    out, j, k = [], 0, 0
    t_end = pts[-1][0]
    while k * dt <= t_end + 1e-9:
        tt = k * dt
        while j + 1 < len(pts) and pts[j + 1][0] <= tt:
            j += 1
        out.append((tt, pts[j][1], pts[j][2], pts[j][3]))
        k += 1
    return out


# ------------------------------------------------------------------ config in the header
def screen_size(hdr):
    try:
        s = json.loads('{' + hdr['cfg_screen'] + '}')['SCREEN']['SIZE']
        return float(s[0]), float(s[1])
    except (KeyError, ValueError, TypeError, IndexError):
        return None


def stick_cfg(hdr):
    try:
        w = json.loads('{' + hdr['cfg_wheel'] + '}')['WHEEL']
        scr = screen_size(hdr)
        cx, cy = w['POS'][0] * scr[0], w['POS'][1] * scr[1]
        rng = w['RANGE'] * scr[0]
        srng = w['SHIFT_RANGE'] * scr[0] if w.get('SHIFT_RANGE_ENABLE') else None
        return cx, cy, rng, srng
    except (KeyError, ValueError, TypeError, IndexError):
        return None


KEYRE = re.compile(r'"([A-Z_0-9]+)":\{[^{}]*?"POS":\[([0-9.eE+-]+),([0-9.eE+-]+)\]')


def key_positions(hdr):
    scr = screen_size(hdr)
    if not scr:
        return []
    out = []
    for m in KEYRE.finditer(hdr.get('cfg_keymaps', '')):
        if m.group(1) in ('WHEEL', 'MOUSE'):
            continue
        out.append((m.group(1), float(m.group(2)) * scr[0], float(m.group(3)) * scr[1]))
    return out


def pick_rotation(panel, contacts, cfg):
    """count first landings near the configured stick for every rotation. the header rotation
    is kept unless another one is clearly better (the capture can run while the foreground
    app is in another orientation, so the header value is only a hint)"""
    if cfg is None or not contacts:
        return panel.rot
    cx, cy, rng, srng = cfg
    reach = 1.3 * (srng or rng)

    def score(r):
        n = 0
        for c in contacts:
            x, y = panel.px(c['frames'][0][1], c['frames'][0][2], r)
            if math.hypot(x - cx, y - cy) < reach:
                n += 1
        return n
    sc = {r: score(r) for r in (0, 1, 2, 3)}
    best = max(sc, key=lambda r: (sc[r], r == panel.rot))
    if sc[panel.rot] >= 0.8 * sc[best]:
        return panel.rot
    return best


# ------------------------------------------------------------------ stick contact metrics
RISE_AT = (20, 40, 60, 80, 100, 150, 200, 300, 400, 600)


def stick_metrics(pts):
    """pts: raw frames (t, x, y, major, pressure) in px, t from the landing"""
    g = hold_resample(pts)
    t = [p[0] for p in g]
    ax, ay = g[0][1], g[0][2]
    dx = [p[1] - ax for p in g]
    dy = [p[2] - ay for p in g]
    r = [math.hypot(a, b) for a, b in zip(dx, dy)]
    n = len(g)
    res = {'dur': t[-1], 'frames': len(pts), 'rmax': max(r)}
    rmax = res['rmax']
    top = [i for i, v in enumerate(r) if v >= 0.92 * rmax] if rmax > 0 else [0]
    rh = st.median([r[i] for i in top])
    i_hold, j_hold = top[0], top[-1]
    res['rhold'] = rh
    res['hold_ms'] = (t[j_hold] - t[i_hold]) * 1000
    res['overshoot_pct'] = (rmax / rh - 1) * 100 if rh > 0 else 0
    i0 = next((i for i, v in enumerate(r) if v > 3), None)
    res['t_move_ms'] = t[i0] * 1000 if i0 is not None else None
    res['first_jump'] = math.hypot(pts[1][1] - pts[0][1], pts[1][2] - pts[0][2])
    if rh >= 30 and i0 is not None:
        hx = st.median(dx[i_hold:j_hold + 1])
        hy = st.median(dy[i_hold:j_hold + 1])
        res['ang'] = math.degrees(math.atan2(-hy, hx))
        for q, name in ((0.5, 't50'), (0.8, 't80'), (0.9, 't90'), (0.98, 't98')):
            j = next((i for i in range(i0, n) if r[i] >= q * rh), None)
            res[name] = (t[j] - t[i0]) * 1000 if j is not None else None
        if res['hold_ms'] >= 300:
            curve = {}
            for ms in RISE_AT:
                k = i0 + int(round(ms / 4.0))
                curve[ms] = min(1.5, r[k] / rh) if k < n else None
            res['curve'] = curve
        L = math.hypot(hx, hy) or 1
        jr = next((i for i in range(i0, n) if r[i] >= 0.9 * rh), i0)
        res['straight_px'] = max([abs(-dx[i] * hy + dy[i] * hx) / L for i in range(i0, jr + 1)] or [0])
        k0 = next((i for i in range(i_hold, j_hold + 1) if t[i] >= t[i_hold] + 0.25), None)
        if k0 is not None and j_hold - k0 > 60 and res['hold_ms'] >= 500:
            seg = [(dx[i], dy[i]) for i in range(k0, j_hold + 1) if abs(r[i] - rh) < 0.15 * rh]
            if len(seg) > 60:
                ux = mean([a for a, b in seg])
                uy = mean([b for a, b in seg])
                L2 = math.hypot(ux, uy) or 1
                if L2 >= 0.7 * rh:
                    along = [(a * ux + b * uy) / L2 for a, b in seg]
                    across = [(-a * uy + b * ux) / L2 for a, b in seg]
                    res['across_sd'], res['along_sd'] = sd(across), sd(along)
                    res['across_pp'], res['along_pp'] = max(across) - min(across), max(along) - min(along)
                    last = [(tt, v) for tt, v in zip(t[k0:j_hold + 1], r[k0:j_hold + 1]) if tt >= t[j_hold] - 1.0]
                    if len(last) > 40 and last[-1][0] - last[0][0] > 0.6:
                        mt, mv = mean([a for a, _ in last]), mean([b for _, b in last])
                        den = sum((a - mt) ** 2 for a, _ in last) or 1
                        res['along_trend'] = sum((a - mt) * (b - mv) for a, b in last) / den
    pk, pk_t, j = 0.0, 0.0, 0
    for i in range(n):
        while t[i] - t[j] > 0.02:
            j += 1
        if t[i] > t[j]:
            v = math.hypot(dx[i] - dx[j], dy[i] - dy[j]) / (t[i] - t[j])
            if v > pk:
                pk, pk_t = v, t[i]
    res['peak_speed'] = pk
    res['peak_at_ms'] = (pk_t - t[i0]) * 1000 if i0 is not None else None
    res['lift_r'] = r[-1]
    res['lift_frac'] = r[-1] / rmax if rmax > 0 else 0
    j = max(0, n - 13)
    res['lift_speed'] = math.hypot(dx[-1] - dx[j], dy[-1] - dy[j]) / max(t[-1] - t[j], 1e-3)
    k = n - 1
    while k > 0 and math.hypot(dx[k] - dx[k - 1], dy[k] - dy[k - 1]) / 0.004 < 30:
        k -= 1
    res['idle_before_lift'] = (t[-1] - t[k]) * 1000
    return res


def axis_cycles(t, s, zone=0.2):
    """cycles of a 1D back and forth series: dwell in each end zone, sweeps between, extremes,
    period. t in seconds. None when the series does not swing"""
    a = [v for tt, v in zip(t, s) if tt > 0.3] or s
    lo, hi = pct(a, 0.05), pct(a, 0.95)
    span = hi - lo
    if span < 100:
        return None
    zl, zr = lo + zone * span, hi - zone * span
    zn = ['L' if v < zl else 'R' if v > zr else 'M' for v in s]
    segs, cur, b0 = [], zn[0], 0
    for i in range(1, len(s)):
        if zn[i] != cur:
            segs.append((cur, b0, i - 1))
            cur, b0 = zn[i], i
    segs.append((cur, b0, len(s) - 1))
    out = {'span': span, 'dwell_L': [], 'dwell_R': [], 'ext_L': [], 'ext_R': [], 'sweep_ms': [],
           'sweep_peak': [], 'over_L': [], 'over_R': [], 'period_ms': [], 'turns': 0}
    last, ent = None, {'L': None, 'R': None}
    sweeps = {'LR': [], 'RL': []}
    for z, a_, b_ in [q for q in segs if q[0] in 'LR']:
        seg = s[a_:b_ + 1]
        d = (t[b_] - t[a_]) * 1000
        if z == 'L':
            out['dwell_L'].append(d)
            out['ext_L'].append(min(seg))
            out['over_L'].append((st.median(seg) - min(seg)) / span * 100)
        else:
            out['dwell_R'].append(d)
            out['ext_R'].append(max(seg))
            out['over_R'].append((max(seg) - st.median(seg)) / span * 100)
        if ent[z] is not None:
            out['period_ms'].append((t[a_] - ent[z]) * 1000)
        ent[z] = t[a_]
        if last and last[0] != z:
            out['turns'] += 1
            out['sweep_ms'].append((t[a_] - t[last[2]]) * 1000)
            i1, i2 = last[2], a_
            pk = 0.0
            for i in range(i1 + 5, i2 + 1):
                pk = max(pk, abs(s[i] - s[i - 5]) / (t[i] - t[i - 5]))
            out['sweep_peak'].append(pk)
            sweeps[last[0] + z].append((i1, i2))
        last = (z, a_, b_)
    curve = {}
    for key, lst in sweeps.items():
        rows = []
        for i1, i2 in lst:
            row = []
            for ms in range(0, 161, 20):
                i = min(len(s) - 1, i1 + int(ms / 4))
                v = (s[i] - lo) / span
                row.append(v if key == 'LR' else 1 - v)
            rows.append(row)
        if rows:
            curve[key] = [p50([r_[k] for r_ in rows]) for k in range(9)]
    out['curve'] = curve
    return out


def fit_circle(xs, ys):
    """algebraic least squares circle: x^2+y^2 = 2ax+2by+c"""
    n = len(xs)
    if n < 10:
        return None
    sx, sy = sum(xs), sum(ys)
    sxx = sum(x * x for x in xs)
    syy = sum(y * y for y in ys)
    sxy = sum(x * y for x, y in zip(xs, ys))
    sz = sum(x * x + y * y for x, y in zip(xs, ys))
    sxz = sum(x * (x * x + y * y) for x, y in zip(xs, ys))
    syz = sum(y * (x * x + y * y) for x, y in zip(xs, ys))
    A = [[sxx, sxy, sx], [sxy, syy, sy], [sx, sy, n]]
    B = [sxz / 2.0, syz / 2.0, sz / 2.0]

    def det(m):
        return (m[0][0] * (m[1][1] * m[2][2] - m[1][2] * m[2][1]) - m[0][1] * (m[1][0] * m[2][2] - m[1][2] * m[2][0])
                + m[0][2] * (m[1][0] * m[2][1] - m[1][1] * m[2][0]))
    D = det(A)
    if abs(D) < 1e-9:
        return None
    sol = []
    for k in range(3):
        M = [row[:] for row in A]
        for i in range(3):
            M[i][k] = B[i]
        sol.append(det(M) / D)
    a, b, c = sol  # the system above solves for (a, b, c/2): the right side was halved
    R2 = 2 * c + a * a + b * b
    return (a, b, math.sqrt(R2)) if R2 > 0 else None


# ------------------------------------------------------------------ classification
class Item:
    def __init__(self, c, pts, phase):
        self.c, self.pts, self.phase = c, pts, phase
        self.start, self.end = c['start'], c['end']
        self.x0, self.y0 = pts[0][1], pts[0][2]
        self.dur = pts[-1][0]
        self.exc = max(math.hypot(p[1] - self.x0, p[2] - self.y0) for p in pts)
        self.kind = 'other'
        self.key = None


def classify(items, cfg, keys, hdr):
    scr = screen_size(hdr) or (2560.0, 1600.0)
    for it in items:
        ph = it.phase
        near = None
        for name, kx, ky in keys:
            d = math.hypot(it.x0 - kx, it.y0 - ky)
            if d < 110 and (near is None or d < near[1]):
                near = (name, d)
        if cfg:
            cx, cy, rng, srng = cfg
            in_zone = math.hypot(it.x0 - cx, it.y0 - cy) < 2.2 * (srng or rng)
        else:
            in_zone = it.x0 < 0.45 * scr[0] and it.y0 > 0.45 * scr[1]
        press_phase = any(k in ph for k in PRESS_PHASES)
        if 'combo' in ph:
            it.kind = 'stick' if (in_zone and it.dur >= 1.0 and it.exc >= 100) else 'press'
        elif press_phase:
            it.kind = 'press'
        elif near and it.exc < 120 and not (in_zone and it.exc >= 100):
            it.kind = 'press'
        elif in_zone and (it.dur >= 0.25 or any(k in ph for k in ('flick', 'stopgo', 'free'))):
            it.kind = 'stick'
        elif it.dur >= 0.35:
            it.kind = 'press'
        if it.kind == 'press' and near:
            it.key = near[0]


# ------------------------------------------------------------------ report
class Out:
    def __init__(self):
        self.lines, self.M, self.J = [], {}, {}

    def p(self, s=''):
        self.lines.append(s)

    def metric(self, key, vals, unit='', n=1, label=None):
        a = clean(vals)
        self.p('  %-38s %s' % (label or key, fmt(a, unit, n)))
        if a:
            self.M[key] = pct(a, .5)
            self.J[key] = {'p10': pct(a, .1), 'p50': pct(a, .5), 'p90': pct(a, .9), 'n': len(a)}


def agg(rows, key):
    return [r.get(key) for r in rows if r.get(key) is not None]


def report_pushes(o, name, rows):
    o.p('\n== %s: %d stick contacts' % (name, len(rows)))
    if not rows:
        return
    o.metric(name + '.dur_s', agg(rows, 'dur'), ' s', 2, 'contact length')
    o.metric(name + '.rhold', agg(rows, 'rhold'), ' px', 0, 'hold radius from landing')
    o.metric(name + '.hold_ms', agg(rows, 'hold_ms'), ' ms', 0, 'time held at the radius')
    for k in ('t50', 't80', 't90', 't98'):
        o.metric(name + '.' + k, agg(rows, k), ' ms', 0, 'rise to %s%% of the hold radius' % k[1:])
    o.metric(name + '.t_move_ms', agg(rows, 't_move_ms'), ' ms', 0, 'landing to first 3 px of motion')
    o.metric(name + '.peak_speed', agg(rows, 'peak_speed'), ' px/s', 0, 'peak speed (20 ms)')
    o.metric(name + '.peak_at_ms', agg(rows, 'peak_at_ms'), ' ms', 0, 'peak speed after the first move')
    o.metric(name + '.overshoot_pct', agg(rows, 'overshoot_pct'), ' %', 1, 'overshoot of the hold radius')
    o.metric(name + '.straight_px', agg(rows, 'straight_px'), ' px', 1, 'path off the straight line (rise)')
    o.metric(name + '.across_sd', agg(rows, 'across_sd'), ' px', 2, 'hold wander sideways sd')
    o.metric(name + '.across_pp', agg(rows, 'across_pp'), ' px', 1, 'hold wander sideways peak to peak')
    o.metric(name + '.along_sd', agg(rows, 'along_sd'), ' px', 2, 'hold wander along the push sd')
    o.metric(name + '.along_pp', agg(rows, 'along_pp'), ' px', 1, 'hold wander along peak to peak')
    o.metric(name + '.along_trend', [abs(v) for v in agg(rows, 'along_trend')], ' px/s', 2, 'radius creep over the last second')
    o.metric(name + '.first_jump', agg(rows, 'first_jump'), ' px', 1, 'first frame after the landing')
    o.metric(name + '.lift_frac', [v * 100 for v in agg(rows, 'lift_frac')], ' %', 0, 'radius at the lift (of the reach)')
    o.metric(name + '.lift_speed', agg(rows, 'lift_speed'), ' px/s', 0, 'speed in the last 50 ms before lift')
    o.metric(name + '.idle_before_lift', agg(rows, 'idle_before_lift'), ' ms', 0, 'still time before the lift')
    curves = [r['curve'] for r in rows if r.get('curve')]
    if curves:
        o.p('  rise curve, share of the hold radius after the first move (p10 / p50 / p90), n=%d' % len(curves))
        cur = {}
        for ms in RISE_AT:
            v = clean([c.get(ms) for c in curves])
            if v:
                o.p('    %4d ms   %.2f / %.2f / %.2f' % (ms, pct(v, .1), pct(v, .5), pct(v, .9)))
                cur[ms] = [pct(v, .1), pct(v, .5), pct(v, .9)]
        o.J[name + '.rise_curve'] = cur
    if name.startswith('dirs') and any(r.get('ang') is not None for r in rows):
        o.p('  by direction (math angle, up = 90):')
        for lo in range(-180, 180, 45):
            sel = [r for r in rows if r.get('ang') is not None and abs((r['ang'] - lo + 180) % 360 - 180) <= 22.5]
            if sel:
                o.p('    %5d deg  n=%d  reach p50 %s  t90 p50 %s  across_sd p50 %s' % (
                    lo, len(sel), f1(p50(agg(sel, 'rhold'))), f1(p50(agg(sel, 't90'))), f1(p50(agg(sel, 'across_sd')), 2)))


def lift_landing(o, name, items):
    if len(items) < 2:
        return
    gaps, d_land, d_lift = [], [], []
    for a, b in zip(items, items[1:]):
        if b.phase != a.phase:
            continue
        gap = (b.start - a.end) * 1000
        gaps.append(gap)
        if gap < 3000:
            d_land.append(math.hypot(b.x0 - a.x0, b.y0 - a.y0))
            d_lift.append(math.hypot(b.x0 - a.pts[-1][1], b.y0 - a.pts[-1][2]))
    o.p('\n== %s: lifts and landings (%d contacts)' % (name, len(items)))
    o.metric(name + '.gap_ms', gaps, ' ms', 0, 'lift to the next landing')
    o.p('  gaps under 400 ms: %d of %d' % (len([g for g in gaps if g < 400]), len(gaps)))
    o.metric(name + '.relanding_from_land', d_land, ' px', 1, 'next landing vs previous landing')
    o.metric(name + '.relanding_from_lift', d_lift, ' px', 1, 'next landing vs previous lift point')
    xs, ys = [i.x0 for i in items], [i.y0 for i in items]
    o.p('  landing spread: x sd %.1f px, y sd %.1f px (mean %.0f, %.0f)' % (sd(xs), sd(ys), mean(xs), mean(ys)))
    o.M[name + '.land_x_sd'], o.M[name + '.land_y_sd'] = sd(xs), sd(ys)


def report_strafe(o, name, items):
    longs = [i for i in items if i.dur >= 2.0]
    o.p('\n== %s: %d stick contacts, %d long, %d lifts inside the phase' % (name, len(items), len(longs), max(0, len(items) - 1)))
    o.M[name + '.touches'] = len(items)
    allc = {k: [] for k in ('dwell_L', 'dwell_R', 'ext_L', 'ext_R', 'sweep_ms', 'sweep_peak', 'over_L', 'over_R', 'period_ms', 'span')}
    curves = {'LR': [], 'RL': []}
    turns = 0
    for it in longs:
        g = hold_resample(it.pts)
        t = [p[0] for p in g]
        x0 = g[0][1]
        res = axis_cycles(t, [p[1] - x0 for p in g])
        if not res:
            continue
        turns += res['turns']
        allc['span'].append(res['span'])
        for k in allc:
            if k != 'span':
                allc[k] += res[k]
        for k, v in res['curve'].items():
            curves[k].append(v)
    o.p('  turns detected: %d' % turns)
    o.metric(name + '.span', allc['span'], ' px', 0, 'left to right span')
    o.metric(name + '.ext_L', allc['ext_L'], ' px', 0, 'left end (from the landing)')
    o.metric(name + '.ext_R', allc['ext_R'], ' px', 0, 'right end (from the landing)')
    o.metric(name + '.dwell_L', allc['dwell_L'], ' ms', 0, 'dwell at the left end')
    o.metric(name + '.dwell_R', allc['dwell_R'], ' ms', 0, 'dwell at the right end')
    o.metric(name + '.sweep_ms', allc['sweep_ms'], ' ms', 0, 'time crossing the middle 60%')
    o.metric(name + '.sweep_peak', allc['sweep_peak'], ' px/s', 0, 'peak speed in a sweep')
    o.metric(name + '.period_ms', allc['period_ms'], ' ms', 0, 'full cycle (end to the same end)')
    o.metric(name + '.over_L', allc['over_L'], ' %', 1, 'left end overshoot (of the span)')
    o.metric(name + '.over_R', allc['over_R'], ' %', 1, 'right end overshoot (of the span)')
    for k, rows in curves.items():
        if rows:
            cv = [p50([r[i] for r in rows]) for i in range(9)]
            o.p('  sweep %s, share of the span every 20 ms after leaving the end zone: %s' % (k, ' '.join(f1(v, 2) for v in cv)))
            o.J[name + '.sweep_curve_' + k] = cv


def report_reverse(o, name, items):
    o.p('\n== %s: %d stick contacts' % (name, len(items)))
    acc = {k: [] for k in ('sweep_ms', 'sweep_peak', 'dwell_L', 'dwell_R', 'span')}
    for it in [i for i in items if i.dur >= 1.5]:
        g = hold_resample(it.pts)
        t = [p[0] for p in g]
        x = [p[1] - g[0][1] for p in g]
        y = [p[2] - g[0][2] for p in g]
        mx, my = mean(x), mean(y)
        sxx = sum((a - mx) ** 2 for a in x)
        syy = sum((b - my) ** 2 for b in y)
        sxy = sum((a - mx) * (b - my) for a, b in zip(x, y))
        th = 0.5 * math.atan2(2 * sxy, sxx - syy)
        res = axis_cycles(t, [a * math.cos(th) + b * math.sin(th) for a, b in zip(x, y)])
        if res:
            for k in acc:
                v = res[k]
                acc[k] += v if isinstance(v, list) else [v]
    o.metric(name + '.span', acc['span'], ' px', 0, 'span along the main axis')
    o.metric(name + '.sweep_ms', acc['sweep_ms'], ' ms', 0, 'time crossing the middle 60%')
    o.metric(name + '.sweep_peak', acc['sweep_peak'], ' px/s', 0, 'peak speed')
    o.metric(name + '.dwell_L', acc['dwell_L'], ' ms', 0, 'dwell at one end')
    o.metric(name + '.dwell_R', acc['dwell_R'], ' ms', 0, 'dwell at the other end')


def report_circles(o, name, items):
    o.p('\n== %s: %d stick contacts' % (name, len(items)))
    rad, dev, per, jit = [], [], [], []
    for it in [i for i in items if i.dur >= 1.5]:
        g = hold_resample(it.pts)
        xs, ys = [p[1] for p in g], [p[2] for p in g]
        fit = fit_circle(xs[::3], ys[::3])
        if not fit:
            continue
        a, b, R = fit
        if R < 25 or R > 2000:
            continue
        rad.append(R)
        dev.append(sd([math.hypot(x - a, y - b) - R for x, y in zip(xs, ys)]) / R * 100)
        ang = [math.atan2(y - b, x - a) for x, y in zip(xs, ys)]
        un = [ang[0]]
        for v in ang[1:]:
            un.append(un[-1] + (v - un[-1] + math.pi) % (2 * math.pi) - math.pi)
        w = 50
        om = [abs((un[i + w] - un[i]) / (w * 0.004)) / (2 * math.pi) for i in range(0, len(un) - w, 25)]
        om = [v for v in om if v > 0.2]
        if om:
            per += [1000.0 / v for v in om]
            jit.append(sd(om) / mean(om) * 100)
    o.metric(name + '.radius', rad, ' px', 0, 'fitted circle radius')
    o.metric(name + '.radial_dev', dev, ' %', 1, 'radius wobble sd (of the radius)')
    o.metric(name + '.rev_period_ms', per, ' ms', 0, 'time for one turn (200 ms windows)')
    o.metric(name + '.speed_jitter', jit, ' %', 0, 'turn speed variation in a contact')


def report_free(o, name, items, phase_len):
    o.p('\n== %s: %d stick contacts over %.0f s' % (name, len(items), phase_len))
    if not items:
        return
    on = sum(i.dur for i in items)
    o.p('  thumb on the stick %.0f%% of the time, %.1f touches per minute' % (on / phase_len * 100 if phase_len else 0, len(items) / phase_len * 60 if phase_len else 0))
    sp, rr = [], []
    for it in items:
        g = hold_resample(it.pts, 0.02)
        for a, b in zip(g, g[1:]):
            sp.append(math.hypot(b[1] - a[1], b[2] - a[2]) / 0.02)
        rr += [math.hypot(p[1] - g[0][1], p[2] - g[0][2]) for p in g]
    o.metric(name + '.speed_moving', [v for v in sp if v > 30], ' px/s', 0, 'speed while moving (20 ms)')
    if rr:
        o.p('  time by radius: ' + ' '.join('%s %.0f%%' % (lab, 100.0 * sum(1 for v in rr if lo <= v < hi) / len(rr)) for lab, lo, hi in (('<10px', 0, 10), ('10-100', 10, 100), ('100-250', 100, 250), ('250-350', 250, 350), ('>350', 350, 1e9))))


def major_stats(o, name, items):
    lvl, sdv, ar, steps, spd, land, lift = [], [], [], [], [], [], []
    for it in items:
        mj = [p[3] for p in it.pts if p[3] > 0]
        if len(mj) < 6:
            continue
        lvl.append(mean(mj))
        sdv.append(sd(mj))
        a1 = lag1(mj)
        if a1 is not None:
            ar.append(a1)
        steps += [abs(mj[i] - mj[i - 1]) for i in range(1, len(mj))]
        land.append(mj[:8])
        lift.append(mj[-5:])
        vs, ms = [], []
        for a, b in zip(it.pts, it.pts[1:]):
            dt = b[0] - a[0]
            if dt > 0.004 and b[3] > 0:
                vs.append(math.hypot(b[1] - a[1], b[2] - a[2]) / dt)
                ms.append(b[3])
        c = corr(vs, ms)
        if c is not None:
            spd.append(c)
    if not lvl:
        return
    o.p('\n== %s: TOUCH_MAJOR over %d contacts (raw, axis max 255)' % (name, len(lvl)))
    o.metric(name + '.major_mean', lvl, '', 1, 'level (mean per contact)')
    o.metric(name + '.major_sd', sdv, '', 2, 'sd inside a contact')
    o.metric(name + '.major_ar1', ar, '', 2, 'lag 1 autocorrelation')
    o.metric(name + '.major_vs_speed', spd, '', 2, 'correlation with speed')
    if steps:
        o.p('  frame to frame step: 0 %.0f%%, 1 %.0f%%, 2 %.0f%%, 3+ %.0f%%' % tuple(
            100.0 * sum(1 for v in steps if lo <= v < hi) / len(steps) for lo, hi in ((0, 1), (1, 2), (2, 3), (3, 1e9))))
    nl = min(len(l) for l in land)
    nu = min(len(l) for l in lift)
    o.p('  first frames after landing, median each: ' + ' '.join(f1(p50([l[i] for l in land])) for i in range(nl)))
    o.p('  last frames before the lift, median each: ' + ' '.join(f1(p50([l[i] for l in lift])) for i in range(nu)))


def report_presses(o, name, items):
    o.p('\n== %s: %d press contacts' % (name, len(items)))
    if not items:
        return
    taps = [i for i in items if i.dur < 0.3]
    holds = [i for i in items if i.dur >= 0.3]
    o.p('  taps under 0.3 s: %d, holds: %d' % (len(taps), len(holds)))
    o.metric(name + '.tap_dur_ms', [i.dur * 1000 for i in taps], ' ms', 0, 'tap length')
    o.metric(name + '.hold_dur_s', [i.dur for i in holds], ' s', 2, 'hold length')
    o.metric(name + '.excursion', [i.exc for i in items], ' px', 1, 'furthest from the landing')
    o.metric(name + '.hold_wander_sd', [math.hypot(sd([p[1] for p in i.pts]), sd([p[2] for p in i.pts])) for i in holds], ' px', 2, 'hold wander (sd)')
    by = {}
    for it in items:
        by.setdefault(it.key or '?', []).append(it)
    gaps = []
    for k, lst in by.items():
        lst.sort(key=lambda i: i.start)
        gaps += [(b.start - a.end) * 1000 for a, b in zip(lst, lst[1:]) if (b.start - a.end) < 2.0]
        if k != '?' and len(lst) >= 2:
            o.p('  %-10s n=%d  landing spread sd x %.1f y %.1f px  dur p50 %.2f s' % (k, len(lst), sd([i.x0 for i in lst]), sd([i.y0 for i in lst]), p50([i.dur for i in lst])))
    o.metric(name + '.inter_gap_ms', gaps, ' ms', 0, 'gap between presses of one key')
    o.metric(name + '.first_frame_dt', [(i.pts[1][0] - i.pts[0][0]) * 1000 for i in items], ' ms', 1, 'landing to the second frame')


def report_frames(o, name, syn, items):
    if len(syn) < 20:
        return
    ev = sorted([(i.start, 1) for i in items] + [(i.end, -1) for i in items])
    times = [e[0] for e in ev]
    cum, c = [], 0
    for _, d in ev:
        c += d
        cum.append(c)
    solo, multi = [], []
    for a, b in zip(syn, syn[1:]):
        dt = (b - a) * 1000
        if dt > 40:
            continue
        i = bisect.bisect_right(times, a) - 1
        n = cum[i] if i >= 0 else 0
        if n == 1:
            solo.append(dt)
        elif n >= 2:
            multi.append(dt)
    o.p('\n== %s: report cadence' % name)
    o.metric(name + '.dt_solo_ms', solo, ' ms', 2, 'frame gap, one finger down')
    o.metric(name + '.dt_multi_ms', multi, ' ms', 2, 'frame gap, two or more fingers')
    for lab, v in (('one finger', solo), ('two or more fingers', multi)):
        if len(v) >= 20:
            med = pct(sorted(v), .5)
            o.p('  report rate, %-20s %.1f Hz (median gap %.2f ms, %.1f%% of gaps within 10%% of it)' % (lab, 1000.0 / med, med, 100.0 * sum(1 for x in v if abs(x - med) <= 0.1 * med) / len(v)))


def report_combo(o, name, sticks, presses):
    o.p('\n== %s: stick while other fingers press (%d stick, %d press contacts)' % (name, len(sticks), len(presses)))
    if not sticks or not presses:
        return
    near, base = [], []
    for s in sticks:
        g = hold_resample(s.pts)
        ts = [p[0] + s.start for p in g]
        ev = [e for e in [p.start for p in presses] + [p.end for p in presses] if s.start < e < s.end]

        def pos(tt):
            i = min(len(g) - 1, max(0, bisect.bisect_left(ts, tt)))
            return g[i][1], g[i][2]
        for e in ev:
            x0, y0 = pos(e - 0.1)
            x1, y1 = pos(e + 0.1)
            near.append(math.hypot(x1 - x0, y1 - y0))
        step = 50
        for i in range(0, len(g) - step, step * 2):
            if all(abs(ts[i] - e) > 0.4 for e in ev):
                base.append(math.hypot(g[i + step][1] - g[i][1], g[i + step][2] - g[i][2]))
    o.metric(name + '.disp_near_events', near, ' px', 1, 'stick moved within +-100 ms of a press')
    o.metric(name + '.disp_baseline', base, ' px', 1, 'stick moved in a quiet 200 ms')


# ------------------------------------------------------------------ mapper csv
def read_csv(path):
    rows = []
    for line in open(path, errors='replace'):
        if line.startswith('#') or line.startswith('t,ev'):
            continue
        f = line.rstrip('\n').split(',', 5)
        if len(f) < 6:
            continue
        try:
            rows.append((float(f[0]), f[1], int(f[2]), int(f[3]), int(f[4]), f[5]))
        except ValueError:
            continue
    return rows


def mapper_report(o, path, stick_items):
    rows = read_csv(path)
    o.p('\n== mapper csv %s' % path)
    if not rows:
        o.p('  empty')
        return
    ev = {}
    for r in rows:
        ev[r[1]] = ev.get(r[1], 0) + 1
    o.p('  rows: ' + ', '.join('%s %d' % kv for kv in sorted(ev.items())))
    keys = [r for r in rows if r[1] == 'key' and r[5].split()[0] in ('KEY_A', 'KEY_D', 'KEY_W', 'KEY_S')]
    ups = [r for r in rows if r[1] == 'wheel_up']
    downs = [r for r in rows if r[1] == 'wheel_down']
    flips = lifted = 0
    for i, k in enumerate(keys):
        if k[5].split()[1] != 'up':
            continue
        nxt = next((q for q in keys[i + 1:] if q[5].split()[1] == 'down' and q[0] - k[0] < 0.4), None)
        if nxt:
            flips += 1
            if any(k[0] <= u[0] <= nxt[0] + 0.05 for u in ups):
                lifted += 1
    o.p('  direction flips (a key up then another down within 400 ms): %d, wheel lifted in the flip: %d' % (flips, lifted))
    gs = [float(r[5].split('=')[1]) for r in rows if r[1] == 'grace_start']
    gc = sum(1 for r in rows if r[1] == 'grace_cancel')
    if gs:
        o.p('  release grace: started %d, cancelled by a key %d, ran out %d, sampled %s' % (len(gs), gc, len(gs) - gc, fmt(gs, ' ms', 0)))
    o.p('  wheel touches down %d, up %d' % (len(downs), len(ups)))
    starts = sorted(i.start for i in stick_items)
    ends = sorted(i.end for i in stick_items)

    def nearest(lst, t):
        if not lst:
            return None
        k = bisect.bisect_left(lst, t)
        c = [lst[j] for j in (k - 1, k) if 0 <= j < len(lst)]
        return min(c, key=lambda v: abs(v - t))
    dl, ul = [], []
    for r in downs:
        n = nearest(starts, r[0])
        if n is not None and abs(n - r[0]) < 0.2:
            dl.append((n - r[0]) * 1000)
    for r in ups:
        n = nearest(ends, r[0])
        if n is not None and abs(n - r[0]) < 0.2:
            ul.append((n - r[0]) * 1000)
    o.metric('mapper.down_to_panel_ms', dl, ' ms', 1, 'wheel_down row to the panel landing')
    o.metric('mapper.up_to_panel_ms', ul, ' ms', 1, 'wheel_up row to the panel lift')
    if not dl and downs:
        o.p('  no csv row lines up with a panel contact within 200 ms: the clocks may not match')
    lat_land, lat_move = [], []
    dirkeys = [r for r in keys if r[5].split()[1] == 'down']
    for k in dirkeys:
        tk = k[0]
        cur = next((i for i in stick_items if i.start <= tk <= i.end), None)
        if cur:
            g = hold_resample(cur.pts, 0.004)
            i = min(len(g) - 1, int((tk - cur.start) / 0.004))
            j = next((j for j in range(i, len(g)) if math.hypot(g[j][1] - g[i][1], g[j][2] - g[i][2]) > 3), None)
            if j is not None and (j - i) * 0.004 < 0.4:
                lat_move.append((j - i) * 4.0)
        else:
            nxt = next((i for i in stick_items if tk <= i.start <= tk + 0.4), None)
            if nxt:
                lat_land.append((nxt.start - tk) * 1000)
                g = hold_resample(nxt.pts, 0.004)
                j = next((j for j in range(len(g)) if math.hypot(g[j][1] - g[0][1], g[j][2] - g[0][2]) > 3), None)
                if j is not None:
                    lat_move.append((nxt.start - tk) * 1000 + j * 4.0)
    o.metric('mapper.key_to_landing_ms', lat_land, ' ms', 0, 'direction key down to a new landing')
    o.metric('mapper.key_to_motion_ms', lat_move, ' ms', 0, 'direction key down to 3 px of motion')
    mvt = [r[0] for r in rows if r[1] == 'wheel_move']
    li = []
    for k in dirkeys:
        j = bisect.bisect_left(mvt, k[0])
        if j < len(mvt) and mvt[j] - k[0] < 0.4:
            li.append((mvt[j] - k[0]) * 1000)
    o.metric('mapper.key_to_first_send_ms', li, ' ms', 1, 'direction key down to the first wheel_move')
    if len(mvt) > 50:
        o.metric('mapper.send_dt_ms', [(b - a) * 1000 for a, b in zip(mvt, mvt[1:]) if b - a < 0.05], ' ms', 2, 'gap between wheel_move rows')


# ------------------------------------------------------------------ main
def analyse(path, mapper_csv=None, rotation=None):
    hdr, axes, phases = read_capture(path)
    panel = Panel(hdr, rotation)
    cfg = stick_cfg(hdr)
    keys = key_positions(hdr)
    o = Out()
    o.p('capture %s  mode=%s  proto=%s  panel=%s  display=%s  rotation(header)=%s' % (path, hdr.get('mode', '?'), hdr.get('proto', '1'), hdr.get('name', '?'), hdr.get('display', '?'), hdr.get('rotation', '?')))
    for k in ('model', 'android', 'refresh', 'mapper_md5', 'date'):
        if k in hdr:
            o.p('  %s: %s' % (k, hdr[k]))
    if cfg:
        o.p('stick centre (%.0f, %.0f) px  RANGE %.0f px  SHIFT_RANGE %s px (from the layout)' % (cfg[0], cfg[1], cfg[2], '%.0f' % cfg[3] if cfg[3] else 'off'))
    else:
        o.p('no stick config in the header: the stick is taken as any contact that lands in the lower left')
    o.p('mapped buttons in the header: %d' % len(keys))
    env = hdr.get('_env') or []
    if env:
        o.p('display and foreground app, %d samples 5 s apart (### ENV):' % len(env))
        for idx, lab in ((1, 'display'), (2, 'surfaceflinger'), (3, 'focus')):
            cnt = {}
            for ln in env:
                parts = ln.split('|')
                if len(parts) > idx:
                    cnt[parts[idx].strip()] = cnt.get(parts[idx].strip(), 0) + 1
            for k, n in sorted(cnt.items(), key=lambda kv: -kv[1])[:4]:
                o.p('  %-14s x%-3d %s' % (lab, n, k.replace('~', ' / ')[:200]))
    if axes:
        o.p('panel axes: ' + ' | '.join(a.strip() for a in axes if 'ABS_MT' in a)[:500])
    per_phase, allc = [], []
    for ph in phases:
        cs, syn = parse_contacts(ph['lines'])
        per_phase.append((ph['name'], cs, syn))
        allc += cs
    if rotation is None:
        stick_ph = [c for n_, cs_, _ in per_phase if n_ in ('sprint_w', 'walk_w', 'dirs', 'flick', 'stopgo') for c in cs_]
        panel.rot = pick_rotation(panel, stick_ph or allc, cfg)
    o.p('rotation used: %d, contacts: %d over %d phase(s)' % (panel.rot, len(allc), len(phases)))

    all_items, ph_items = [], {}
    for name, cs, syn in per_phase:
        its = [Item(c, to_px(panel, c), name) for c in cs]
        classify(its, cfg, keys, hdr)
        tt = [c['start'] for c in cs] + [c['end'] for c in cs] + syn
        ph_items[name] = (its, syn, (max(tt) - min(tt)) if tt else 0)
        all_items += its
    sticks = [i for i in all_items if i.kind == 'stick']
    o.p('stick contacts %d, press contacts %d, other %d' % (len(sticks), sum(1 for i in all_items if i.kind == 'press'), sum(1 for i in all_items if i.kind == 'other')))

    all_rows = []
    for name, (its, syn, plen) in ph_items.items():
        st_items = [i for i in its if i.kind == 'stick']
        pr_items = [i for i in its if i.kind == 'press']
        if name.startswith('rest'):
            o.p('\n== %s: %d contacts, %d SYN frames (a quiet panel reports nothing)' % (name, len(its), len(syn)))
            continue
        rows = [stick_metrics(i.pts) for i in st_items if len(i.pts) >= 3 and i.dur >= 0.05]
        all_rows += rows
        if 'strafe' in name:
            report_strafe(o, name, st_items)
            lift_landing(o, name + '.touches', st_items)
        elif 'revers' in name:
            report_reverse(o, name, st_items)
        elif 'circle' in name:
            report_circles(o, name, st_items)
        elif not any(k in name for k in PRESS_PHASES) and 'combo' not in name:
            report_pushes(o, name, rows)
            lift_landing(o, name, st_items)
            if 'free' in name:
                report_free(o, name, st_items, plen)
        if 'combo' in name:
            report_combo(o, name, st_items, pr_items)
        if pr_items:
            report_presses(o, name + '.btn', pr_items)
            major_stats(o, name + '.btn', pr_items)
        if st_items or pr_items:
            report_frames(o, name, syn, [i for i in its if i.kind in ('stick', 'press')])
    if sticks:
        major_stats(o, 'stick', sticks)
        report_pushes(o, 'all_stick', all_rows)
    if mapper_csv:
        mapper_report(o, mapper_csv, sticks)
    return o, hdr


def raw_resolution(path):
    # A real thumb reports every raw value of the panel (each last digit about 10%); a mapper that
    # sends whole pixels reports raw values that are all multiples of the same step (one digit 100%).
    out = ['', '== raw coordinate resolution (last digit of the raw value, getevent -l hex lines)']
    for axis in ('X', 'Y'):
        cnt = [0] * 10
        rx = re.compile(r'ABS_MT_POSITION_' + axis + r'\s+([0-9a-fA-F]{8})')
        with open(path, errors='replace') as fh:
            for line in fh:
                m = rx.search(line)
                if m:
                    cnt[int(m.group(1), 16) % 10] += 1
        n = sum(cnt)
        if n:
            top = max(cnt)
            out.append('  %s n=%d share per last digit %s  top digit %.0f%% (%s)' % (
                axis, n, ' '.join('%.2f' % (c / n) for c in cnt), 100.0 * top / n,
                'whole pixels, a mapper mark' if top > 0.5 * n else 'all raw values used, like a thumb'))
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('capture')
    ap.add_argument('--mapper-csv')
    ap.add_argument('--compare', help='another capture (the real one) printed next to this one')
    ap.add_argument('--calib', help='write every number as json')
    ap.add_argument('--rotation', type=int)
    a = ap.parse_args()
    o, hdr = analyse(a.capture, a.mapper_csv, a.rotation)
    print('\n'.join(o.lines))
    print('\n'.join(raw_resolution(a.capture)))
    if a.compare:
        o2, _ = analyse(a.compare, None, a.rotation)
        print('\n== side by side (p50)        this | other')
        for k in sorted(set(o.M) & set(o2.M)):
            print('  %-42s %10.2f | %10.2f' % (k, o.M[k], o2.M[k]))
    if a.calib:
        json.dump({'header': hdr, 'metrics': o.J, 'p50': o.M}, open(a.calib, 'w'), indent=1, default=float)
        print('\njson written to', a.calib)


if __name__ == '__main__':
    main()
