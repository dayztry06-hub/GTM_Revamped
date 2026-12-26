#!/data/data/com.termux/files/usr/bin/bash
# Records the touch panel while you work through 16 guided phases (about 9 minutes).
#   bash capture_touch_forensic.sh real     (mapper stopped, your own thumb on the glass)
#   bash capture_touch_forensic.sh mapper   (mapper running, keyboard and mouse; also copies the mapper csv)
#   bash capture_touch_forensic.sh real_game [minutes]    your own thumb IN THE GAME, 5 minutes by default
#   bash capture_touch_forensic.sh mapper_game [minutes]  mapper running, keyboard IN THE GAME
#   bash capture_touch_forensic.sh real_circles [minutes]  your own thumb IN THE GAME doing the circle routine (printed first), 8 minutes by default
#   bash capture_touch_forensic.sh real_scroll            your own thumb scrolling in the game, 7 phases, about 8 minutes, one bell pattern per phase
# The two game modes record one long phase (free_game) after a 20 second countdown so you can switch to the game
# (spoken cues when termux-tts-speak exists, a bell at the start and end), and sample the display refresh rate
# and the foreground app every 5 seconds into an ### ENV section. Termux keeps running in the background.
# Output: /sdcard/Download/touch_forensic_<mode>_<tag>_<time>.log  (and for mapper modes the csv)
# The log has a header (device, panel axes, layout stick and buttons) and one getevent -lt block per phase.
# Each phase starts with a 3 second countdown, a bell, and the same text on screen (and spoken when
# termux-tts-speak exists). Hands off the screen during the countdown.
case "$(basename "$0")" in capture-scroll*) DEFMODE=real_scroll ;; *) DEFMODE=real ;; esac
MODE="${1:-$DEFMODE}"
TAG="__TAG__"
# notify "title" "text": a heads-up notification, a toast over whatever app is in front, a short buzz and speech,
# so the phases can be followed from inside the game. Needs the Termux:API app and  pkg install termux-api
# (without them only the terminal text and the bell remain). Every call runs in the background.
notify() {
  printf '\a'
  if command -v termux-notification >/dev/null 2>&1; then
    termux-notification --id 7007 --title "$1" --content "$2" --priority max --vibrate 150,100,150 </dev/null >/dev/null 2>&1 &
  fi
  if command -v termux-toast >/dev/null 2>&1; then
    termux-toast -g top -b "#202020" -c "#ffffff" -s "$1: $2" </dev/null >/dev/null 2>&1 &
  fi
  if command -v termux-tts-speak >/dev/null 2>&1; then
    termux-tts-speak "$1. $2" </dev/null >/dev/null 2>&1 &
  fi
}
# banner "title" "text": a short heads-up banner that drops down over the game (scroll capture only).
# Uses termux-notification (priority max, its own id each time) and removes it again after 8 seconds.
# Without Termux:API it falls back to a root shell notification.
BANN=0
banner() {
  BANN=$((BANN + 1)); BID=$((7100 + BANN))
  printf '\a'
  if command -v termux-notification >/dev/null 2>&1; then
    termux-notification --id "$BID" --title "$1" --content "$2" --priority max </dev/null >>"$WORK/banner.log" 2>&1
    BRC=$?
    if [ "$BANN" = 1 ]; then echo "    first banner sent, exit code $BRC"; [ -s "$WORK/banner.log" ] && sed 's/^/    banner says: /' "$WORK/banner.log"; fi
    ( sleep 8; termux-notification-remove "$BID" </dev/null >/dev/null 2>&1 ) </dev/null >/dev/null 2>&1 &
  else
    su -c "cmd notification post -S bigtext -t '$1' hzscroll$BID '$2'" </dev/null >/dev/null 2>&1 &
  fi
}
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

GAME=0
case "$MODE" in *_game|real_circles|real_scroll) GAME=1 ;; esac
case "$MODE" in real*) su -c 'pkill -9 -f "[g]o-touch-mapper_hz"' </dev/null >/dev/null 2>&1 || true ;; esac
MINS="${2:-5}"
[ "$MODE" = real_circles ] && MINS="${2:-8}"
ROUTINE="CIRCLE ROUTINE, in the game lobby or training, thumb on the stick, count the turns, no timing needed:
 1 slow circles, full push to the edge, thumb stays down: 15 clockwise, then 15 counter clockwise
 2 normal pace circles like looking around while running: 25 clockwise, 25 counter clockwise
 3 fast circles: 15 clockwise, 15 counter clockwise
 4 half push circles (walk ring, thumb well inside the edge): 8 each way
 5 step circles, like pressing keys one after the other: go around the 8 directions in order, about 0.15 s on each, 8 turns each way
 6 reversals: one turn clockwise then straight into one turn counter clockwise without lifting, 10 times
 7 arcs: quarter and half turns, up to right to down and back, lift between them, 15 each way
 8 validation: strafe left right at your normal pace 20 times, sweep up down through the centre 20 times, hold up 3 s and hold down 3 s, 6 times each, lift between holds
pause a second between the blocks, the order does not matter, mistakes are fine, just keep going"
ROUTINE_SCROLL="SCROLL ROUTINE, open the small loot window with a long loot list in it, your own thumb inside that window, scroll the list:
 you hear N bells = phase N starts after a short pause, ONE bell = the phase is over, then 8 seconds, then the next bells
 swipe about once a second, alternate finger up (list goes down), finger down, until the single bell. mistakes are fine
 1 bell   SHORT: small nudges, one or two rows of the list
 2 bells  MEDIUM: about half the window height
 3 bells  LONG: the whole window height, from the bottom of the window to the top
 4 bells  MIXED: any size in any order, like looking for an item, going past it and back
 5 bells  FLICK: fast long flicks, let go while the finger is still moving, let the list glide
 6 bells  SLOW: slow deliberate drags, medium length, finger stays down the whole way
 7 bells  BURST: 3 to 5 quick swipes in the same direction one after the other, wait 1.5 seconds, same again the other way
swipe where you really swipe in the window, start spots can vary. phase 1 starts 30 seconds after the countdown begins"
if [ "$GAME" = 1 ]; then
  case "$MODE" in
    real_game)   TXT="play your normal match with your own thumb: move with the stick, strafe, sprint, fight, use the buttons" ;;
    mapper_game) TXT="play your normal match with keyboard and mouse through the mapper: move, strafe, sprint, fight, use the buttons" ;;
    real_circles) TXT="circle routine, see the list printed above" ;;
    real_scroll) TXT="scroll routine, see the list printed above" ;;
    *) echo "unknown mode $MODE"; exit 1 ;;
  esac
  if [ "$MODE" = real_scroll ]; then
    cat > "$WORK/phases" <<'EOF'
scroll_short|60|loot list: small nudges, one or two rows, up then down, about one a second
scroll_medium|60|loot list: medium swipes, about half the window height, alternate up and down
scroll_long|70|loot list: long swipes, the whole window height, alternate up and down
scroll_mixed|60|loot list: any size in any order, like hunting for an item
scroll_flick|45|fast long flicks, lift while the finger is still moving, let the list glide
scroll_slow|50|slow deliberate drags, medium length, finger stays down the whole way
scroll_burst|45|3 to 5 quick swipes in one direction in a row, wait 1.5 seconds, then the other direction
EOF
  else
    echo "free_game|${HZ_GAME_SECS:-$((MINS * 60))}|$TXT" > "$WORK/phases"
  fi
elif [ "$MODE" = real ]; then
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
  if [ "$GAME" = 1 ]; then
    CD="${HZ_COUNTDOWN:-20}"
    if [ "$MODE" = real_scroll ]; then
      if [ "$N" = 1 ]; then CD="${HZ_COUNTDOWN:-30}"; echo; printf '%s\n' "$ROUTINE_SCROLL"; else CD="${HZ_GAP:-8}"; fi
    fi
    if [ "$MODE" = real_circles ]; then
      CD="${HZ_COUNTDOWN:-60}"
      echo
      printf '%s\n' "$ROUTINE"
    fi
    if [ "$MODE" = real_scroll ]; then
      echo "    phase $N starts in $CD seconds (bell count $N, then it records for $SECS s, ONE bell ends it)"
      LBL="${NAME#scroll_}"
      if [ "$N" = 1 ]; then
        banner "SCROLL LOGGER" "banner test, switch to the game now. phase 1 ($LBL) in $CD s"
        if command -v termux-notification >/dev/null 2>&1; then echo "    banners: termux-notification"; else echo "    banners: root cmd notification (no termux-api)"; fi
      else
        banner "SCROLL $N/$TOTAL $LBL" "starts in $CD s, get ready"
      fi
      sleep "$CD"
      echo
      banner "GO $N/$TOTAL $LBL" "$TXT"
      B=0
      while [ "$B" -lt "$N" ]; do printf '\a'; sleep 0.5; B=$((B + 1)); done
      sleep 1
    else
      echo "    open the game now, recording starts in $CD seconds and runs $MINS minutes"
      notify "SWITCH TO THE GAME" "recording starts in $CD seconds, runs $((SECS / 60)) min $((SECS % 60)) s"
      sleep "$CD"
      echo
      notify "RECORDING" "$TXT"
    fi
    touch "$WORK/rec"
    (
      TICK=0
      while [ -e "$WORK/rec" ]; do
        TICK=$((TICK + 1)); EL=$((TICK * 5 - 5))
        if [ "$MODE" != real_scroll ] && [ "$EL" -gt 0 ] && [ $((EL % 60)) -eq 0 ] && [ "$EL" -lt "$SECS" ]; then
          notify "RECORDING" "minute $((EL / 60)) done, $(( (SECS - EL + 59) / 60 )) to go"
        fi
        if [ "$MODE" != real_scroll ] && [ "$EL" -eq $((SECS - 30 - (SECS - 30) % 5)) ] && [ "$SECS" -gt 60 ]; then
          notify "RECORDING" "30 seconds left, keep playing"
        fi
        T="$(date +%s.%N)"
        D="$(su -c 'dumpsys display' 2>/dev/null | grep -i -m6 'mActiveMode\|activeMode\|renderFrameRate\|mRefreshRate' | cut -c1-240 | tr '\n' '~')"
        S="$(su -c 'dumpsys SurfaceFlinger' 2>/dev/null | grep -i -m4 'refresh rate\|activeMode\|vsyncPeriod' | cut -c1-200 | tr '\n' '~')"
        F="$(su -c 'dumpsys window' 2>/dev/null | grep -m1 mCurrentFocus | cut -c1-160)"
        echo "$T|$D|$S|$F" >> "$WORK/env"
        sleep 5
      done
    ) </dev/null >/dev/null 2>&1 &
  else
    notify "$NAME ($SECS s)" "$TXT"
    for i in 3 2 1; do printf ' %s' "$i"; sleep 1; done
    echo
  fi
  [ "$MODE" = real_scroll ] || printf '\a'
  echo "GO"
  su -c "timeout $SECS getevent -lt $DEV" > "$WORK/$NAME.raw" 2>/dev/null </dev/null
  rm -f "$WORK/rec"
  if [ "$GAME" = 1 ] && [ "$MODE" != real_scroll ]; then
    notify "DONE" "recording finished, you can leave the game and open Termux"
  fi
  if [ "$MODE" = real_scroll ]; then
    if [ "$N" -lt "$TOTAL" ]; then banner "STOP $N/$TOTAL $LBL" "hands off, next phase in ${HZ_GAP:-8} s"; else banner "STOP $N/$TOTAL $LBL" "last phase over, saving the log"; fi
  fi
  { echo "### PHASE $NAME"; cat "$WORK/$NAME.raw"; } >> "$OUT"
  printf '\a'
  echo "done $NAME"
done < "$WORK/phases"

if [ -s "$WORK/env" ]; then
  { echo "### ENV"; cat "$WORK/env"; } >> "$OUT"
fi
case "$MODE" in mapper|mapper_game)
  CSV="$(su -c 'ls -t /data/local/tmp/forensic_*.csv 2>/dev/null | head -1')"
  if [ -n "$CSV" ]; then
    DST="/sdcard/Download/forensic_mapper_${TAG}_${STAMP}.csv"
    su -c "cp $CSV $DST && chmod 666 $DST"
    echo "mapper csv: $DST"
  else
    echo "no mapper forensic csv found in /data/local/tmp"
  fi ;;
esac
[ "$MODE" = real_scroll ] && banner "SCROLL LOGGER DONE" "log saved, open Termux and send it"
rm -rf "$WORK"
echo
echo "saved: $OUT"
ls -l "$OUT"
