#!/data/data/com.termux/files/usr/bin/bash
# Records the touch panel while you use the joystick and long presses, in prompted phases.
#   bash capture_touch_forensic.sh real     (mapper stopped, your own thumb on the glass)
#   bash capture_touch_forensic.sh mapper   (mapper running, keyboard keys; also copies the mapper csv)
# Output goes to /sdcard/Download/touch_forensic_<mode>_<tag>_<time>.log
# The log holds a header, the layout WHEEL/SCREEN block and one getevent -lt capture per phase.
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
FLAT="$(su -c "cat $CFG" 2>/dev/null | tr -d ' \n\t\r')"
CWHEEL="$(printf '%s' "$FLAT" | grep -o '"WHEEL":{[^{}]*}' | head -1)"
CSCREEN="$(printf '%s' "$FLAT" | grep -o '"SCREEN":{[^{}]*}' | head -1)"

{
  echo "### HEADER"
  echo "tool=capture_touch_forensic $TAG"
  echo "mode=$MODE"
  echo "date=$(date '+%F %T')"
  echo "name=NVTCapacitiveTouchScreen $DEV"
  echo "x_max=${XMAX:-16000}"
  echo "y_max=${YMAX:-25600}"
  echo "display=${DISP:-2560x1600}"
  echo "rotation=${ROT:-1}"
  echo "cfg_wheel=${CWHEEL}"
  echo "cfg_screen=${CSCREEN}"
  echo "cfg_file=$CFG"
} > "$WORK/head"
cat "$WORK/head" > "$OUT"

if [ "$MODE" = real ]; then
  S1="strafe: flick your thumb left and right on the stick, fast and slow, about 20 seconds"
  S2="free: walk the stick in every direction, circles, diagonals, stops and restarts, 25 seconds"
  S3="sprint: push the stick up to the sprint ring and hold 4 s, let go, repeat, 25 seconds"
  S4="presses: press and hold other buttons for 1 to 5 seconds, any order, 25 seconds"
else
  S1="strafe: spam A and D, fast and slow, 20 seconds"
  S2="free: W A S D in every combination, circles, diagonals, stops, 25 seconds"
  S3="sprint: hold shift plus W for 4 s, let go, repeat, 25 seconds"
  S4="presses: hold other mapped buttons for 1 to 5 seconds, 25 seconds"
fi

run_phase() {
  NAME="$1"; SECS="$2"; TXT="$3"
  echo
  echo "next -> $TXT"
  echo "hands off the screen. starting in:"
  for i in 3 2 1; do printf ' %s' "$i"; sleep 1; done
  echo
  echo "GO ($SECS s)  $NAME"
  su -c "timeout $SECS getevent -lt $DEV" > "$WORK/$NAME.raw" 2>/dev/null
  echo "done $NAME"
  { echo "### PHASE $NAME"; cat "$WORK/$NAME.raw"; } >> "$OUT"
}

run_phase strafe 20 "$S1"
run_phase free   25 "$S2"
run_phase sprint 25 "$S3"
run_phase press  25 "$S4"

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
