# go-touch-mapper — modified build: handover notes

This is a modified copy of [RiderLty/go-touch-mapper](https://github.com/RiderLty/go-touch-mapper) (upstream release v5.1.0, upstream commit `5f8a780`). It maps keyboard, mouse and controller input to touch on Android, by creating virtual input devices through `/dev/uinput`.

This document covers the build setup and the fixes listed under **Changes in this build**. The build also contains other edits made by the owner that this document does not cover. Run `git diff upstream/master..my-build` to see every change against upstream, and review anything not listed here yourself.

---

## 1. Environment

| Item | Value |
|---|---|
| Device | Lenovo Legion Y700 (Gen 3), arm64, rooted |
| Shell | Termux (install from F-Droid or Termux GitHub releases, not Play Store) |
| Source folder | `/data/data/com.termux/files/home/go-touch-mapper` (`~/go-touch-mapper` in Termux) |
| Run folder | `/data/local/tmp` (binary, `game.json`, `log.txt`) |
| Go | Termux `golang` package (`go.mod` asks for 1.24.x; newer Go fetches it) |
| Web UI | React + Vite in `go-touch-mapper-gh-pages/` |

Why two folders: Termux's home is mounted so the root/shell user cannot execute files from it. The binary is built in Termux, then copied to `/data/local/tmp` and run as root.

**Uninstalling Termux deletes the source folder.** Push to GitHub before reinstalling or clearing Termux data. `/data/local/tmp` survives.

---

## 2. Building

### 2.1 Packages
```
pkg install golang nodejs git -y
```

### 2.2 Web UI (must be built before Go)
The Go binary embeds `go-touch-mapper-gh-pages/build` at compile time. Whatever is in that folder when you compile is what the control panel serves.

```
cd ~/go-touch-mapper/go-touch-mapper-gh-pages
rm -f yarn.lock          # upstream yarn.lock is malformed (parse error at line 674)
npm install
rm -rf build && npm run build
cd ..
```

**Mandatory check before every Go build:**
```
ls -la go-touch-mapper-gh-pages/build
grep -c "src=./index-\|src=\"./index-" go-touch-mapper-gh-pages/build/index.html
```
- `build/` must contain only `index.html` (≈376 KB).
- The grep must print `0`.

If grep prints `1`, the page links to a script file that is not embedded, and the panel will load as a blank white page (the HTML returns 200, the `.js`/`.css` return 404). See change 5 for the fix.

### 2.3 Go binary
```
CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w"
```
Add `-a` to force a full rebuild if you suspect stale embedded files. Output: `~/go-touch-mapper/go-touch-mapper` (≈9.7 MB).

### 2.4 Install and run
```
su -c "pkill -f go-touch-mapper"
su -c "cp $HOME/go-touch-mapper/go-touch-mapper /data/local/tmp/go-touch-mapper && chmod 777 /data/local/tmp/go-touch-mapper"
su -c "cd /data/local/tmp && nohup ./go-touch-mapper -c game.json -t -v > log.txt 2>&1 &"
```
Stop: `su -c "pkill -f go-touch-mapper"`. Log: `su -c "cat /data/local/tmp/log.txt"`.

Flags in use:
- `-c game.json`: layout file (created from template if missing)
- `-t`: disable touch mixing (needed when editing the panel on the same device)
- `-v`: vPointer on-screen cursor (requires the vPointer app with overlay permission)

### 2.5 Identifying which binary is running
```
su -c "ls -l /data/local/tmp/go-touch-mapper"
```
The upstream v5.1.0 release binary is **9,895,936 bytes**. Anything else is a local build. Keep a copy of the release under a distinct name, e.g. `~/go-touch-mapper_stock`, and never overwrite it with a local build.

---

## 3. Control panel

- URL: `http://localhost:61070` on the device, or `http://<device-ip>:61070` from a PC on the same network.
- From a PC over USB: `adb forward tcp:61070 tcp:61070`, then open `http://localhost:61070`.
- **No authentication.** Anyone on the same network can open it while the mapper runs. Don't run it on shared Wi-Fi.
- Do not use browser auto-translate on the panel; read the labels below instead.

### Key types (dropdown labels)
| Label | Value | Behaviour |
|---|---|---|
| 同步按下释放 | `PRESS` | Hold: finger down on key down, up on key up |
| 单次点击 | `CLICK` | Single tap on key down |
| 光标智能切换 | `SMART_TOGGLE` | Releases mouse to cursor mode, optional tap at start/end points |
| 连发 | `AUTO_FIRE` | Repeated taps while held |
| 滑动 | `DRAG` | Swipe along set points |
| 多点触摸 | `MULT_PRESS` | Several touch points at once |
| 快捷轮盘 | `WHEEL` | Free look: camera drag originates at this key's position while held |

Mouse-scroll inputs only offer `CLICK` and `DRAG`.

### Settings used in this build's `game.json`
- `MOUSE.SWITCH_KEYS`: `["BTN_MIDDLE"]` (middle mouse toggles mapping on/off; the click is consumed)
- `MOUSE.SPEED`: camera look sensitivity `[x, y]`. Affects camera only, not the cursor.
- Cursor speed is not set by the mapper. Without `-v` it follows Android pointer speed (`settings put system pointer_speed <-7..7>`). With `-v` it moves 1 px per mouse count (set by mouse DPI).

---

## 4. Changes in this build

Each change lists the files touched and a verification command.

### Change 1: steady hold for `PRESS` keys
**Problem:** upstream re-moved a held touch every 15 ms with a fresh random offset, so held keys (e.g. right-mouse aim) jittered.
**Fix:** that move in the hold loop is replaced with a comment; the finger stays put until release.
**File:** `handler.go`
**Verify:** `grep -n "no hold jitter" handler.go` → 1 line.

### Change 2: camera resume delay after `SMART_TOGGLE` closes
**Problem:** on second press, upstream handed the mouse back to the camera and tapped the close button at the same moment. Mouse movement put the camera finger onto the still-open UI, which consumed it and left the camera unresponsive.
**Fix:** close tap first → wait `RESUME_DELAY` ms → release any stale camera touch → return mouse to camera. Reopening during the wait cancels the hand-back (generation counter).
**Files:** new `smart_toggle_fix.go`; `handler.go` (two close paths call `smart_toggle_close`, `resume_delay` read from config, `smart_toggle_bump()` on open).
**Config:** per key `"RESUME_DELAY": <ms>`, default **300**.
**Verify:** `grep -n "smart_toggle\|resume_delay" handler.go` → 5 lines.

### Change 3: camera resume delay after free look (`WHEEL`) release
**Fix:** on key release, normal mouse look is blocked for `RESUME_DELAY` ms. Mouse movement inside the window is dropped (not queued), so the camera doesn't jump when it resumes.
**Files:** new `view_resume_delay.go`; `handler.go` (`block_view_for(...)` in WHEEL key-up, `if view_blocked() { return }` at top of `handel_view_move`).
**Config:** per key `"RESUME_DELAY": <ms>`, default **75**. Independent of change 2's default.
**Verify:** `grep -n "block_view_for\|view_blocked" handler.go` → 2 lines.

### Change 4: vPointer idle CPU fix
**Problem:** in `-v` mode, `loop_handel_v_mouse_wheel_move` (`v_mouse.go`) stopped sleeping after 200 ms idle and spun, holding one core at 100% for the whole session.
**Fix:** when idle, sleep 10 ms per loop.
**File:** `v_mouse.go`
**Verify:** `grep -n "counter >= 200" v_mouse.go` → 1 line. Runtime: `su -c "top -n 1 | grep go-touch"` shows low single-digit CPU when idle (measured 3.5–11% vs a pegged core before).

### Change 5: web UI build fix
**Problem:** in the local build, the single-file inliner and the HTML minifier interacted badly; the page referenced a script that was not embedded, giving a blank panel.
**Fix:** `minifySingleFileHtml()` removed from the plugin list.
**File:** `go-touch-mapper-gh-pages/vite.config.js`
**Verify:** the check in section 2.2.

### Optional: English label for free look
```
sed -i 's|<MenuItem value={"WHEEL"}>快捷轮盘</MenuItem>|<MenuItem value={"WHEEL"}>Free look</MenuItem>|' go-touch-mapper-gh-pages/src/components/ConfigManager.jsx
```
Rebuild the web UI and the binary afterward.

---

## 5. Runtime notes and known issues

- **Not a daemon.** Single foreground process; no service, no boot start. `nohup` keeps it alive after Termux closes; reboot or `pkill` ends it.
- **Ports:** 61070 TCP (panel), 61069 UDP (only with `-r`), vPointer on 6533/6534/6535 locally.
- **Orientation polling:** without `-v`, `listen_device_orientation` runs `dumpsys input` once per second. Small but constant cost; a candidate for a slower interval.
- **Joystick loop:** wakes every 4 ms regardless of input. Cheap; could sleep when no WASD keys are held.
- **Free look:** the finger touches down on the first mouse move after the key press, not on the key press itself.
- **`-v` mode:** only left click acts as a click; right/middle are not passed as clicks.
- **Game rules:** many competitive mobile games prohibit keyboard/mouse mapping. Check the game's terms.

---

## 6. Troubleshooting history (things that bit us)

| Symptom | Cause | Fix |
|---|---|---|
| `cp: bad '//go-touch-mapper_arm64'` | `~` inside `su -c "..."` expands to root's home | Use `$HOME` |
| `Permission denied` running binary | Run as Termux user, not root | Prefix with `su -c` |
| `pkg`/`git`/`go` "not found" | Typed inside a root shell (`#` prompt) | `exit` back to `~ $` |
| `yarn install` SyntaxError at 674 | Malformed upstream `yarn.lock` | `rm yarn.lock`, use npm |
| Panel blank white, `.js` 404 | Web build not inlined | Change 5 + section 2.2 check |
| "Stock" binary also blank | Local build had been copied over the stock file | Re-download release, check size 9,895,936 |
| `pkg install perl` tar errors | Broken Termux package state | Avoid perl; use `go run` helpers, or `termux-change-repo` |
| Can't type while mapper runs | Foreground process holds the session | New Termux session, or run with `nohup … &` |
| Source gone | Termux uninstalled | Push to GitHub; rebuild from this doc |

---

## 7. Git layout

- `upstream` → RiderLty/go-touch-mapper (original)
- `origin` → this repository
- Working branch: `my-build`

Full diff against upstream:
```
git fetch upstream
git diff upstream/master..my-build
```
