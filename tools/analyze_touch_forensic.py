#!/usr/bin/env python3
"""Reads a touch forensic capture (tools/capture_touch_forensic.sh) and reports
how the joystick and the long presses behave: speed, endpoint drift, direction
flips with and without a lift, release behavior, press length and wander.

    python3 analyze_touch_forensic.py touch_forensic_real_120000.log
    python3 analyze_touch_forensic.py capture.log --mapper-csv forensic_20261223_120000.csv --json out.json

The capture is a getevent -lt log of the touch panel with a header. The same
tool reads a capture of a real thumb and a capture of the mapper (the kernel
module puts mapper touches on the panel too), so both can be compared side by
side. --mapper-csv adds the mapper's own decisions (keys, grace, wheel moves).
Standard library only.
"""
import argparse, json, math, re, statistics as st, sys

EV = re.compile(r'\[\s*([\d.]+)\]\s+(?:/dev/input/event\d+:\s+)?(EV_\w+)\s+(\w+)\s+([0-9a-fA-F]+)')


def s32(h):
    v = int(h, 16)
    return v - (1 << 32) if v & 0x80000000 else v


def pct(a, q):
    a = sorted(a)
    return a[min(len(a) - 1, max(0, int(round(q * (len(a) - 1)))))] if a else float('nan')


def fmt(a, unit='', n=1):
    if not a:
        return 'n/a'
    return 'p10 %.*f  p50 %.*f  p90 %.*f  max %.*f%s (n=%d)' % (n, pct(a, .1), n, pct(a, .5), n, pct(a, .9), n, max(a), unit, len(a))


def sd(a):
    return st.pstdev(a) if len(a) > 1 else 0.0


# ---------------------------------------------------------------- capture file
def read_capture(path):
    hdr, phases, cur = {}, [], None
    sect = None
    with open(path, errors='replace') as f:
        for line in f:
            line = line.rstrip('\n')
            if line.startswith('### HEADER'):
                sect = 'h'
            elif line.startswith('### PHASE'):
                cur = {'name': line.split(None, 2)[2].strip() if len(line.split(None, 2)) > 2 else 'phase', 'lines': []}
                phases.append(cur)
                sect = 'p'
            elif sect == 'h' and '=' in line:
                k, v = line.split('=', 1)
                hdr[k.strip()] = v.strip()
            elif sect == 'p':
                cur['lines'].append(line)
    if not phases:  # a bare getevent log
        with open(path, errors='replace') as f:
            phases = [{'name': 'all', 'lines': f.read().split('\n')}]
    return hdr, phases


class Panel:
    """raw panel units to screen pixels (landscape surface), the way InputReader does it"""

    def __init__(self, hdr, rotation=None):
        self.xr = float(hdr.get('x_max', 16000)) + 1
        self.yr = float(hdr.get('y_max', 25600)) + 1
        try:
            w, h = [float(v) for v in hdr.get('display', '2560x1600').lower().split('x')]
        except ValueError:
            w, h = 2560.0, 1600.0
        self.wn, self.hn = min(w, h), max(w, h)  # natural (portrait) width and height
        self.rot = rotation if rotation is not None else int(float(hdr.get('rotation', 1)))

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
    """slot aware contacts: start, end, frames [(t, X, Y, major, pressure)]"""
    slot, active, done, pend = 0, {}, [], {}
    last = {}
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
            for sl, d in pend.items():
                c = active.get(sl)
                if c is None:
                    continue
                last[sl].update(d)
                L = last[sl]
                if 'ABS_MT_POSITION_X' in L and 'ABS_MT_POSITION_Y' in L:
                    c['frames'].append((ts, L['ABS_MT_POSITION_X'], L['ABS_MT_POSITION_Y'], L.get('ABS_MT_TOUCH_MAJOR', 0), L.get('ABS_MT_PRESSURE', 0)))
            pend = {}
    for c in active.values():  # still down at the end of the phase
        if c['frames']:
            c['end'] = c['frames'][-1][0]
            c['open'] = True
            done.append(c)
    done.sort(key=lambda c: c['start'])
    return [c for c in done if len(c['frames']) >= 2]


# ---------------------------------------------------------------- geometry
def to_px(panel, c, rot=None):
    out = []
    for t, X, Y, mj, pr in c['frames']:
        x, y = panel.px(X, Y, rot)
        out.append((t - c['start'], x, y, mj))
    return out


def stick_cfg(hdr):
    """WHEEL and SCREEN come into the header as compact json fragments (cfg_wheel, cfg_screen)"""
    try:
        w = json.loads('{' + hdr['cfg_wheel'] + '}')['WHEEL']
        scr = json.loads('{' + hdr['cfg_screen'] + '}')['SCREEN']['SIZE']
        cx, cy = w['POS'][0] * scr[0], w['POS'][1] * scr[1]
        rng = w['RANGE'] * scr[0]
        srng = w['SHIFT_RANGE'] * scr[0] if w.get('SHIFT_RANGE_ENABLE') else None
        return cx, cy, rng, srng
    except (KeyError, ValueError, TypeError, IndexError):
        return None


def pick_rotation(panel, contacts, cfg, hdr):
    """the header says it, but the capture can also tell: the rotation that lands the most
    contact starts near the configured stick centre wins"""
    if cfg is None:
        return panel.rot
    cx, cy, rng, srng = cfg
    best, score = panel.rot, -1
    for r in (0, 1, 2, 3):
        n = 0
        for c in contacts:
            x, y = panel.px(c['frames'][0][1], c['frames'][0][2], r)
            if math.hypot(x - cx, y - cy) < 2.2 * (srng or rng):
                n += 1
        if n > score or (n == score and r == panel.rot):
            best, score = r, n
    return best


# ---------------------------------------------------------------- stick contacts
def hold_resample(pts, dt=0.008):
    """sample and hold on a fixed grid: the kernel only reports a frame when a value changed,
    so a quiet thumb produces few frames and the statistics have to be weighted by time"""
    out, j = [], 0
    t_end = pts[-1][0]
    k = 0
    while k * dt <= t_end + 1e-9:
        tt = k * dt
        while j + 1 < len(pts) and pts[j + 1][0] <= tt:
            j += 1
        out.append((tt, pts[j][1], pts[j][2], pts[j][3]))
        k += 1
    return out


def analyse_stick(c, pts, cfg):
    pts = hold_resample(pts)
    t = [p[0] for p in pts]
    ax, ay = pts[0][1], pts[0][2]
    dx = [p[1] - ax for p in pts]
    dy = [p[2] - ay for p in pts]
    r = [math.hypot(a, b) for a, b in zip(dx, dy)]
    dur = t[-1]
    n = len(pts)
    res = {'dur': dur, 'frames': n, 'rmax': max(r), 'land_dx': None, 'land_dy': None}
    if cfg:
        res['land_dx'], res['land_dy'] = ax - cfg[0], ay - cfg[1]
    # hold radius: median radius over the frames that sit at 92 percent or more of the furthest reach
    top = [i for i, v in enumerate(r) if v >= 0.92 * res['rmax']]
    rh = st.median([r[i] for i in top]) if top else res['rmax']
    res['rhold'] = rh
    i_hold = top[0] if top else 0
    # the hold ends where the radius last stays at 92 percent or more
    j_hold = top[-1] if top else n - 1
    res['hold_ms'] = (t[j_hold] - t[i_hold]) * 1000
    # speed to the hold radius, from the first frame that moved past 3 px
    if rh >= 30:
        i0 = next((i for i, v in enumerate(r) if v > 3), None)
        if i0 is not None:
            res['t_move'] = t[i0]
            for q, name in ((0.5, 't50'), (0.9, 't90'), (0.98, 't98')):
                j = next((i for i in range(i0, n) if r[i] >= q * rh), None)
                if j is not None:
                    res[name] = (t[j] - t[i0]) * 1000
        # hold wander over the stretch that is held at the hold radius, 250 ms after the arrival
        k0 = next((i for i in range(i_hold, j_hold + 1) if t[i] >= t[i_hold] + 0.25), None)
        seg = [(dx[i], dy[i]) for i in range(k0, j_hold + 1)] if k0 is not None else []
        seg = [(a_, b_) for a_, b_ in seg if abs(math.hypot(a_, b_) - rh) < 0.15 * rh]
        if len(seg) > 30:
            ux, uy = (sum(a_ for a_, b_ in seg) / len(seg)), (sum(b_ for a_, b_ in seg) / len(seg))
            L = math.hypot(ux, uy) or 1
            if L >= 0.7 * rh:  # a contact that held several directions has no single aim to measure against
                along = [((a_ * ux + b_ * uy) / L) for a_, b_ in seg]
                across = [((-a_ * uy + b_ * ux) / L) for a_, b_ in seg]
                res['hold_along_sd'], res['hold_across_sd'] = sd(along), sd(across)
                res['hold_across_pp'] = max(across) - min(across)
                res['hold_along_pp'] = max(along) - min(along)
        # drift of the radius over the last second of the hold
        last = [(tt, v) for tt, v in zip(t[:j_hold + 1], r[:j_hold + 1]) if tt >= t[j_hold] - 1.0]
        if len(last) > 20 and last[-1][0] - last[0][0] > 0.6:
            mt = sum(a_ for a_, _ in last) / len(last)
            mv = sum(b_ for _, b_ in last) / len(last)
            den = sum((a_ - mt) ** 2 for a_, _ in last) or 1
            res['drift_pxs'] = sum((a_ - mt) * (b_ - mv) for a_, b_ in last) / den
    # peak speed over 40 ms
    pk = 0.0
    j = 0
    for i in range(n):
        while t[i] - t[j] > 0.04:
            j += 1
        if t[i] > t[j]:
            pk = max(pk, math.hypot(dx[i] - dx[j], dy[i] - dy[j]) / (t[i] - t[j]))
    res['peak_speed'] = pk
    # lift: where and how long after the last real motion
    res['lift_r'] = r[-1]
    res['lift_frac'] = r[-1] / res['rmax'] if res['rmax'] > 0 else 0
    k = n - 1
    while k > 0 and math.hypot(dx[k] - dx[k - 1], dy[k] - dy[k - 1]) / max(t[k] - t[k - 1], 1e-3) < 30:
        k -= 1
    res['idle_before_lift'] = (t[-1] - t[k]) * 1000
    # direction reversals on the principal axis without a lift
    if res['rmax'] > 30:
        mx, my = sum(dx) / n, sum(dy) / n
        sxx = sum((a - mx) ** 2 for a in dx)
        syy = sum((b - my) ** 2 for b in dy)
        sxy = sum((a - mx) * (b - my) for a, b in zip(dx, dy))
        th = 0.5 * math.atan2(2 * sxy, sxx - syy)
        pc = [a * math.cos(th) + b * math.sin(th) for a, b in zip(dx, dy)]
        amp = max(abs(v) for v in pc)
        side, flips, last_i = 0, [], 0
        for i, v in enumerate(pc):
            s = 1 if v > 0.4 * amp else -1 if v < -0.4 * amp else 0
            if s != 0:
                if side != 0 and s != side:
                    flips.append((t[last_i], t[i]))
                side, last_i = s, i
        res['reversals'] = len(flips)
        res['sweeps_ms'] = [(b - a) * 1000 for a, b in flips]
    return res


def classify(pts_by_contact, cfg, panel):
    """stick contact: lands within reach of the stick centre. press: anything else that lasts 0.35 s or more."""
    stick, press = [], []
    for c, pts in pts_by_contact:
        x0, y0 = pts[0][1], pts[0][2]
        dur = pts[-1][0]
        if cfg:
            cx, cy, rng, srng = cfg
            if math.hypot(x0 - cx, y0 - cy) < 2.2 * (srng or rng) and dur >= 0.25:
                stick.append((c, pts))
                continue
        elif x0 < 0.45 * panel.hn and y0 > 0.45 * panel.wn and dur >= 0.25:
            stick.append((c, pts))
            continue
        if dur >= 0.35:
            press.append((c, pts))
    return stick, press


def analyse_press(c, pts):
    t = [p[0] for p in pts]
    ax, ay = pts[0][1], pts[0][2]
    rel = [(p[1] - ax, p[2] - ay) for p in pts]
    r = [math.hypot(a, b) for a, b in rel]
    mj = [p[3] for p in pts if p[3] > 0]
    steps = [abs(mj[i] - mj[i - 1]) for i in range(1, len(mj))]
    return {'dur': t[-1], 'excursion': max(r), 'sd': math.hypot(sd([a for a, b in rel]), sd([b for a, b in rel])),
            'major_mean': st.mean(mj) if mj else 0, 'major_sd': sd(mj), 'major_max': max(mj) if mj else 0,
            'step1': sum(1 for s in steps if s == 1) / len(steps) if steps else 0}


# ---------------------------------------------------------------- mapper csv
def read_csv(path):
    rows, cfg = [], {}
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
        if f[1] == 'cfg':
            for kv in f[5].split():
                if '=' in kv:
                    k, v = kv.split('=', 1)
                    cfg[k] = v
            cfg['init'] = (int(f[3]), int(f[4]))
    return rows, cfg


def mapper_report(path, out):
    rows, cfg = read_csv(path)
    out.append('\n== mapper side (%s)' % path)
    if not rows:
        out.append('  empty')
        return {}
    ev = {}
    for r in rows:
        ev[r[1]] = ev.get(r[1], 0) + 1
    out.append('  rows: ' + ', '.join('%s %d' % kv for kv in sorted(ev.items())))
    # key flips: a direction key up followed by a direction key down inside 400 ms
    keys = [r for r in rows if r[1] == 'key' and r[5].split()[0] in ('KEY_A', 'KEY_D', 'KEY_W', 'KEY_S')]
    ups = [r for r in rows if r[1] == 'wheel_up']
    downs = [r for r in rows if r[1] == 'wheel_down']
    flips, lifted = 0, 0
    for i, k in enumerate(keys):
        if k[5].split()[1] != 'up':
            continue
        nxt = next((q for q in keys[i + 1:] if q[5].split()[1] == 'down' and q[0] - k[0] < 0.4), None)
        if nxt:
            flips += 1
            if any(k[0] <= u[0] <= nxt[0] + 0.05 for u in ups):
                lifted += 1
    out.append('  direction flips (key up then another key down within 400 ms): %d, wheel touch lifted during the flip: %d' % (flips, lifted))
    gs = [float(r[5].split('=')[1]) for r in rows if r[1] == 'grace_start']
    gc = sum(1 for r in rows if r[1] == 'grace_cancel')
    if gs:
        out.append('  release grace: started %d, cancelled by a key %d, ran out %d, sampled ms %s' % (len(gs), gc, len(gs) - gc, fmt(gs, ' ms', 0)))
    out.append('  wheel touches down %d, up %d' % (len(downs), len(ups)))
    # speed: first sent position after a key down until 98.5 percent of the target distance
    init = cfg.get('init')
    res = {'flips': flips, 'lifted_in_flip': lifted}
    if init:
        t98 = []
        i = 0
        while i < len(rows):
            r = rows[i]
            if r[1] == 'wheel_move' and 't=' in r[5]:
                tx, ty = [int(v) for v in r[5].split()[0][2:].split(':')]
                full = math.hypot(tx - init[0], ty - init[1])
                if full > 60:
                    t0 = r[0]
                    j = i
                    while j < len(rows) and rows[j][1] == 'wheel_move' and rows[j][0] - t0 < 1.5:
                        if math.hypot(rows[j][3] - init[0], rows[j][4] - init[1]) >= 0.985 * full:
                            t98.append((rows[j][0] - t0) * 1000)
                            break
                        j += 1
                    while i < len(rows) and rows[i][1] == 'wheel_move' and rows[i][0] - t0 < 1.5:
                        i += 1
                    continue
            i += 1
        if t98:
            out.append('  speed, sent position to 98.5 percent of the target (from the first move after rest): ' + fmt(t98, ' ms', 0))
            res['t98_ms'] = t98
    return res


# ---------------------------------------------------------------- report
def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('capture')
    ap.add_argument('--mapper-csv')
    ap.add_argument('--json')
    ap.add_argument('--rotation', type=int, help='force the display rotation 0..3 (the capture header or the stick position normally decide)')
    a = ap.parse_args()

    hdr, phases = read_capture(a.capture)
    panel = Panel(hdr, a.rotation)
    cfg = stick_cfg(hdr)
    out = []
    out.append('capture %s  mode=%s  panel=%s  display=%s  rotation(header)=%s' % (a.capture, hdr.get('mode', '?'), hdr.get('name', '?'), hdr.get('display', '?'), hdr.get('rotation', '?')))
    if cfg:
        out.append('stick centre (%.0f, %.0f) px  RANGE %.0f px  SHIFT_RANGE %s px (from the layout)' % (cfg[0], cfg[1], cfg[2], '%.0f' % cfg[3] if cfg[3] else 'off'))
    else:
        out.append('no stick config in the header: the stick is taken as any contact that lands in the lower left')

    allc = []
    for ph in phases:
        for c in parse_contacts(ph['lines']):
            c['phase'] = ph['name']
            allc.append(c)
    if a.rotation is None:
        panel.rot = pick_rotation(panel, allc, cfg, hdr)
    out.append('rotation used: %d, contacts: %d over %d phase(s)' % (panel.rot, len(allc), len(phases)))
    pcs = [(c, to_px(panel, c)) for c in allc]
    stick, press = classify(pcs, cfg, panel)
    out.append('stick contacts: %d, long presses (>= 0.35 s, off the stick): %d' % (len(stick), len(press)))
    js = {'stick': [], 'press': []}

    # ---- stick
    S = [dict(analyse_stick(c, p, cfg), phase=c['phase'], start=c['start'], end=c['end']) for c, p in stick]
    js['stick'] = S
    out.append('\n== joystick contacts')
    if S:
        out.append('  duration              ' + fmt([s['dur'] for s in S], ' s', 2))
        out.append('  landing offset from the configured centre (px): ' + (fmt([math.hypot(s['land_dx'], s['land_dy']) for s in S if s['land_dx'] is not None], ' px', 1) if cfg else 'n/a'))
        out.append('  furthest reach        ' + fmt([s['rmax'] for s in S], ' px', 0))
        out.append('  hold radius           ' + fmt([s['rhold'] for s in S if s['dur'] >= 0.6], ' px', 0))
        out.append('  hold time at that radius ' + fmt([s['hold_ms'] for s in S], ' ms', 0))
        out.append('  peak speed (40 ms)    ' + fmt([s['peak_speed'] for s in S], ' px/s', 0))
        for k, label in (('t50', 'to 50% of the hold radius'), ('t90', 'to 90%'), ('t98', 'to 98%')):
            v = [s[k] for s in S if k in s]
            if v:
                out.append('  speed %-26s %s' % (label, fmt(v, ' ms', 0)))
        v = [s['hold_across_sd'] for s in S if 'hold_across_sd' in s]
        if v:
            out.append('  hold wander sideways sd ' + fmt(v, ' px', 2))
            out.append('  hold wander sideways peak to peak ' + fmt([s['hold_across_pp'] for s in S if 'hold_across_pp' in s], ' px', 1))
            out.append('  hold wander along the aim sd ' + fmt([s['hold_along_sd'] for s in S if 'hold_along_sd' in s], ' px', 2))
        v = [s['drift_pxs'] for s in S if 'drift_pxs' in s]
        if v:
            out.append('  radius drift over the last second ' + fmt([abs(x) for x in v], ' px/s', 2) + '  (signed p50 %.2f)' % pct(v, .5))
        out.append('  lift: radius at the last frame, share of the furthest reach ' + fmt([s['lift_frac'] * 100 for s in S], ' %', 0))
        out.append('  lift: idle time before the lift ' + fmt([s['idle_before_lift'] for s in S], ' ms', 0))
        rv = [s['reversals'] for s in S if 'reversals' in s]
        if rv:
            out.append('  direction reversals inside one contact (no lift): total %d over %d contacts, per contact p50 %d max %d' % (sum(rv), len(rv), pct(rv, .5), max(rv)))
            sw = [x for s in S for x in s.get('sweeps_ms', [])]
            if sw:
                out.append('  reversal sweep time across the centre ' + fmt(sw, ' ms', 0))
        # gaps between stick contacts
        order = sorted(S, key=lambda s: s['start'])
        gaps = [(order[i + 1]['start'] - order[i]['end']) * 1000 for i in range(len(order) - 1) if order[i]['phase'] == order[i + 1]['phase']]
        if gaps:
            short = [g for g in gaps if g < 400]
            out.append('  gap between one stick contact ending and the next starting ' + fmt(gaps, ' ms', 0))
            out.append('  gaps under 400 ms (a lift between two directions): %d of %d' % (len(short), len(gaps)))
        # by phase
        for ph in phases:
            sp = [s for s in S if s['phase'] == ph['name']]
            if sp:
                out.append('  phase %-10s contacts %d, lifts under 400 ms: %d, reversals without a lift: %d' % (
                    ph['name'], len(sp),
                    sum(1 for i in range(len(sp) - 1) if (sp[i + 1]['start'] - sp[i]['end']) * 1000 < 400),
                    sum(s.get('reversals', 0) for s in sp)))
        # sprint vs walk by hold radius
        if cfg:
            walk = [s for s in S if s['dur'] >= 0.6 and abs(s['rhold'] - cfg[2]) < 0.3 * cfg[2]]
            run = [s for s in S if cfg[3] and s['dur'] >= 0.6 and abs(s['rhold'] - cfg[3]) < 0.3 * cfg[3]]
            for label, grp in (('near RANGE (%.0f px)' % cfg[2], walk), ('near SHIFT_RANGE (%s px)' % ('%.0f' % cfg[3] if cfg[3] else 'off'), run)):
                if grp:
                    out.append('  holds %s: n=%d, sideways sd %s, to 98%% %s' % (
                        label, len(grp), fmt([g['hold_across_sd'] for g in grp if 'hold_across_sd' in g], ' px', 2),
                        fmt([g['t98'] for g in grp if 't98' in g], ' ms', 0)))
    else:
        out.append('  none found (is the stick in the layout where you used it?)')

    # ---- long presses
    P = [dict(analyse_press(c, p), phase=c['phase']) for c, p in press]
    js['press'] = P
    out.append('\n== long presses')
    if P:
        out.append('  duration              ' + fmt([x['dur'] for x in P], ' s', 2))
        out.append('  wander sd during the hold ' + fmt([x['sd'] for x in P], ' px', 2))
        out.append('  furthest from the landing ' + fmt([x['excursion'] for x in P], ' px', 1))
        out.append('  TOUCH_MAJOR level mean   ' + fmt([x['major_mean'] for x in P], '', 1))
        out.append('  TOUCH_MAJOR sd in a hold ' + fmt([x['major_sd'] for x in P], '', 2))
        out.append('  TOUCH_MAJOR peak         ' + fmt([x['major_max'] for x in P], '', 0))
        out.append('  share of +-1 steps       ' + fmt([x['step1'] * 100 for x in P], ' %', 0))
    else:
        out.append('  none found')

    # ---- stick TOUCH_MAJOR
    mj = []
    for c, p in stick:
        mj += [q[3] for q in p if q[3] > 0]
    if mj:
        out.append('\n== joystick TOUCH_MAJOR (raw): ' + fmt(mj, '', 1))

    if a.mapper_csv:
        js['mapper'] = mapper_report(a.mapper_csv, out)
    text = '\n'.join(out)
    print(text)
    if a.json:
        json.dump(js, open(a.json, 'w'), indent=1, default=float)
        print('\njson written to', a.json)


if __name__ == '__main__':
    main()
