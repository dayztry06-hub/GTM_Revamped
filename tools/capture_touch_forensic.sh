#!/data/data/com.termux/files/usr/bin/bash
# Records the touch panel while you work through 16 guided phases (about 9 minutes).
#   bash capture_touch_forensic.sh real     (mapper stopped, your own thumb on the glass)
#   bash capture_touch_forensic.sh mapper   (mapper running, keyboard and mouse; also copies the mapper csv)
# Output: /sdcard/Download/touch_forensic_<mode>_<tag>_<time>.log  (and for mapper the csv)
# The log has a header (device, panel axes, layout stick and buttons) and one getevent -lt block per phase.
# Each phase starts with a 3 second countdown, a bell, and the same text on screen (and spoken when
# termux-tts-speak exists). Hands off the screen during the countdown.
MODE="${1:-real}"
TAG="__TAG__"
CFG="${HZ_CFG:-/data/local/tmp/game_hz.json}"
STAMP="$(date +%Y%m%d_%H%M%S)"
OUT="/sdcard/Download/touch_forensic_${MODE}_${TAG}_${STAMP}.log"
WORK="${TMPDIR:-$HOME/.cache}/tf_${TAG}_$$"
mkdir -p "$WORK" || exit 1

EV="$(su -c "sed -n '/NVTCapacitiveTouchScreen/,/Handlers/p' /proc/bus/input/devices" | grep -o 'event[0-9]*' | head -1)"
if [ -z "$EV" ]; then echo "no NVTCapacitiveTouchScreen node found"; exit 1; fi
DEV="/dev/input/$EV"
ABS="$(su -c "getevent -lp $DEV")"
XMAX="$(printf '%s\n' "$ABS" | grep ABS_MT_POSITION_X | sed -n 's/.*max \([0-9]*\).*/\1/p' | head -1)"
YMAX="$(printf '%s\n' "$ABS" | grep ABS_MT_POSITION_Y | sed -n 's/.*max \([0-9]*\).*/\1/p' | head -1)"
DISP="$(su -c "wm size" | grep -o '[0-9]*x[0-9]*' | tail -1)"
ROT="$(su -c "dumpsys window displays" | grep -o 'mRotation=[0-9]' | head -1 | cut -d= -f2)"
MODEL="$(getprop ro.product.model)"
ANDR="$(getprop ro.build.version.release)"
REFRESH="$(su -c "dumpsys display" | grep -o 'fps=[0-9.]*' | head -3 | tr '\n' ' ')"
MD5="$(su -c "md5sum /data/local/tmp/go-touch-mapper_hz" 2>/dev/null | cut -d' ' -f1)"
FLAT="$(su -c "cat $CFG" 2>/dev/null | tr -d ' \n\t\r')"
CWHEEL="$(printf '%s' "$FLAT" | grep -o '"WHEEL":{[^{}]*}' | head -1)"
CSCREEN="$(printf '%s' "$FLAT" | grep -o '"SCREEN":{[^{}]*}' | head -1)"
CKEYS="$(printf '%s' "$FLAT" | grep -o '"[A-Z_0-9]*":{[^{}]*"POS":\[[^]]*\][^{}]*}' | tr '\n' ' ')"
CDRIFT="$(printf '%s' "$FLAT" | grep -o '"DRIFT_SCALE":{[^{}]*}' | head -1)"

{
  echo "### HEADER"
  echo "tool=capture_touch_forensic $TAG"
  echo "proto=2"
  echo "mode=$MODE"
  echo "date=$(date '+%F %T')"
  echo "model=$MODEL"
  echo "android=$ANDR"
  echo "refresh=$REFRESH"
  echo "mapper_md5=$MD5"
  echo "name=NVTCapacitiveTouchScreen $DEV"
  echo "x_max=${XMAX:-16000}"
  echo "y_max=${YMAX:-25600}"
  echo "display=${DISP:-2560x1600}"
  echo "rotation=${ROT:-1}"
  echo "cfg_wheel=${CWHEEL}"
  echo "cfg_screen=${CSCREEN}"
  echo "cfg_drift=${CDRIFT}"
  echo "cfg_keymaps=${CKEYS}"
  echo "cfg_file=$CFG"
  echo "### AXES"
  printf '%s\n' "$ABS"
} > "$OUT"

if [ "$MODE" = real ]; then
cat > "$WORK/phases" <<'EOF'
rest|6|hands off the screen completely, do not touch anything
sprint_w|35|push the stick straight up to the sprint ring, hold about 3 seconds, lift, wait 1 second, repeat
walk_w|30|push the stick up gently, only to the walk ring, hold 2 to 3 seconds, lift, repeat
dirs|50|all 8 directions at the sprint ring: up, up right, right, down right, down, down left, left, up left. push, hold 1.5 seconds, lift. go around twice
flick|25|quick short stick flicks in random directions, under half a second each, lift between them
strafe_fast|20|strafe left and right as fast as you can, thumb stays down
strafe_slow|25|strafe left and right at a normal pace, pause half a second at each end, thumb stays down
strafe_lift|25|strafe the way you really play: left, lift when you stop, right, lift. mix lifting and not lifting
reverse|25|push straight up, slide straight down through the centre to down without lifting, then back up. also diagonals back and forth
circles|30|circle the stick slowly clockwise 3 times, fast clockwise 3 times, then the same counter clockwise, thumb stays down
stopgo|25|stutter step: push up, lift fast, push again quickly, like peeking. about 2 pushes a second
free|70|play naturally on the stick like in a match. mix everything
taps|25|tap one button fast, about 3 taps a second, then switch to another button
presses|35|press and hold buttons for 1 to 5 seconds, different buttons, release, repeat
combo|45|hold the stick up at sprint, and while holding it tap and hold other buttons (jump, fire, anything) again and again
rest_end|5|hands off again
EOF
else
cat > "$WORK/phases" <<'EOF'
rest|6|hands off keyboard and mouse completely
sprint_w|35|hold shift and W for about 3 seconds, release, wait 1 second, repeat
walk_w|30|hold W alone for 2 to 3 seconds, release, repeat
dirs|50|all 8 directions with shift: W, W+D, D, S+D, S, S+A, A, W+A. hold 1.5 seconds each, release. go around twice
flick|25|quick taps on W A S D, under half a second each, random directions
strafe_fast|20|spam A and D as fast as you can
strafe_slow|25|A and D at a normal pace, hold each half a second
strafe_lift|25|strafe the way you really play: A, release, D, release. mix gaps and no gaps
reverse|25|W then S straight through without a gap, then back. also diagonals back and forth
circles|30|walk circles with the keys: W, W+D, D, S+D, S, S+A, A, W+A. slow 3 times, fast 3 times, both ways
stopgo|25|stutter step: tap W, release, tap again, like peeking. about 2 a second
free|70|play naturally on the keys like in a match. mix everything
taps|25|tap one mapped button fast, about 3 taps a second, then another button
presses|35|press and hold mapped buttons for 1 to 5 seconds, different buttons, release, repeat
combo|45|hold shift and W, and while holding it tap and hold other mapped buttons (jump, fire, anything) again and again
rest_end|5|hands off again
EOF
fi

TOTAL="$(wc -l < "$WORK/phases")"
N=0
while IFS='|' read -r NAME SECS TXT; do
  N=$((N + 1))
  echo
  echo "[$N/$TOTAL] $NAME ($SECS s)"
  echo "    $TXT"
  printf '\a'
  if command -v termux-tts-speak >/dev/null 2>&1; then
    termux-tts-speak "$NAME. $TXT" >/dev/null 2>&1 </dev/null &
  fi
  for i in 3 2 1; do printf ' %s' "$i"; sleep 1; done
  echo
  printf '\a'
  echo "GO"
  su -c "timeout $SECS getevent -lt $DEV" > "$WORK/$NAME.raw" 2>/dev/null </dev/null
  { echo "### PHASE $NAME"; cat "$WORK/$NAME.raw"; } >> "$OUT"
  printf '\a'
  echo "done $NAME"
done < "$WORK/phases"

if [ "$MODE" = mapper ]; then
  CSV="$(su -c 'ls -t /data/local/tmp/forensic_*.csv 2>/dev/null | head -1')"
  if [ -n "$CSV" ]; then
    DST="/sdcard/Download/forensic_mapper_${TAG}_${STAMP}.csv"
    su -c "cp $CSV $DST && chmod 666 $DST"
    echo "mapper csv: $DST"
  else
    echo "no mapper forensic csv found in /data/local/tmp"
  fi
fi
rm -rf "$WORK"
echo
echo "saved: $OUT"
ls -l "$OUT"
