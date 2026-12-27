#!/usr/bin/env bash
# Runs every tests/*.sh at once, one tmux window each, and prints a summary.
# In the container: /opt/lab/parallel.sh [TESTS_DIR]
# LAB_TIMEOUT (seconds, default 300) is the limit for the whole run.
# Exit 1 on any FAIL, a file without a result, or a file that did not end.
set -u

tests=${1:-/opt/lab/tests}
results=${LAB_RESULTS:-/results}
timeout=${LAB_TIMEOUT:-300}
mkdir -p "$results"

files=()
for f in "$tests"/*.sh; do [ -f "$f" ] && files+=("$f"); done
[ ${#files[@]} -gt 0 ] || { echo "parallel.sh: no test files in $tests" >&2; exit 1; }

tm() { tmux -L parallel -f /dev/null "$@"; }
tm new-session -d -s run -x 200 -y 50 -n wait 'sleep infinity' || exit 1
tm set-option -g remain-on-exit on

started=$SECONDS
for f in "${files[@]}"; do
  n=$(basename "$f" .sh)
  rm -f "$results/$n.tsv" "$results/$n.log" "$results/$n.exit" "$results/$n.time" "$results/$n.screen.txt"
  # shellcheck disable=SC2016
  tm new-window -d -t run: -n "$n" env LAB_RESULTS="$results" bash -c '
    a=$(date +%s.%N)
    bash "$1" >"$2.log" 2>&1
    code=$?
    printf "%s %s\n" "$a" "$(date +%s.%N)" >"$2.time"
    echo "$code" >"$2.exit"
  ' _ "$f" "$results/$n"
done
echo "parallel.sh: ${#files[@]} test files started (limit ${timeout}s)"

while :; do
  left=()
  for f in "${files[@]}"; do
    n=$(basename "$f" .sh)
    [ -f "$results/$n.exit" ] || left+=("$n")
  done
  [ ${#left[@]} -gt 0 ] || break
  [ $((SECONDS - started)) -lt "$timeout" ] || { echo "parallel.sh: time limit reached, still running: ${left[*]}" >&2; break; }
  sleep 0.5
done
tm kill-server 2>/dev/null
elapsed=$((SECONDS - started))

status=0
summary() {
  printf '\n%-16s %5s %5s %5s %8s %8s  %s\n' test PASS FAIL SKIP start end result
  local first='' f n p x s a b res
  first=$(cat "$results"/*.time 2>/dev/null | cut -d' ' -f1 | sort -n | head -n 1)
  for f in "${files[@]}"; do
    n=$(basename "$f" .sh)
    p=0 x=0 s=0 a=- b=- res=ok
    if [ -f "$results/$n.tsv" ]; then
      p=$(grep -c '^PASS' "$results/$n.tsv")
      x=$(grep -c '^FAIL' "$results/$n.tsv")
      s=$(grep -c '^SKIP' "$results/$n.tsv")
    fi
    if [ -f "$results/$n.time" ]; then
      read -r a b <"$results/$n.time"
      a=$(awk -v t="$a" -v z="$first" 'BEGIN{printf "+%.1fs", t-z}')
      b=$(awk -v t="$b" -v z="$first" 'BEGIN{printf "+%.1fs", t-z}')
    fi
    if [ ! -f "$results/$n.exit" ]; then
      res="FAILED (did not end)"
    elif [ $((p + x + s)) = 0 ]; then
      res="FAILED (no result, exit $(cat "$results/$n.exit"))"
    elif [ "$x" != 0 ] || [ "$(cat "$results/$n.exit")" != 0 ]; then
      res=FAILED
    fi
    [ "$res" = ok ] || status=1
    printf '%-16s %5s %5s %5s %8s %8s  %s\n' "$n" "$p" "$x" "$s" "$a" "$b" "$res"
  done
  echo
  for f in "${files[@]}"; do
    n=$(basename "$f" .sh)
    [ -f "$results/$n.tsv" ] && awk -F'\t' -v n="$n" '$1!="PASS"{print $1" "n": "$2" ("$3")"}' "$results/$n.tsv"
    if ! [ -s "$results/$n.tsv" ] || grep -q '^FAIL' "$results/$n.tsv"; then
      [ -s "$results/$n.log" ] && { echo "---- last lines of $n.log"; tail -n 15 "$results/$n.log"; }
    fi
  done
  echo "total: ${#files[@]} files in ${elapsed}s: $([ "$status" = 0 ] && echo PASSED || echo FAILED)"
}
summary >"$results/summary.txt"
cat "$results/summary.txt"
exit "$status"
