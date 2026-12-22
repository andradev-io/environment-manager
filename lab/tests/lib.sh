# Shared by every shell test. Sourced on the host, and prepended to the scripts piped into the containers.
# t <id> <function> <description>: runs the function in its own "set -e" subshell and prints "ok" or "not ok".
t() {
  local id=$1 fn=$2 rc out
  shift 2
  out=$( (set -Eeuo pipefail; trap 'echo "failed at: $BASH_COMMAND"' ERR; "$fn") 2>&1 </dev/null )
  rc=$?
  if [ $rc = 0 ]; then
    echo "ok $id $*"
  else
    echo "not ok $id $* (exit $rc)"
    printf '%s\n' "$out" | tail -n 15 | sed 's/^/#   /'
  fi
}
skip() { echo "skip $1 $2"; }
# A case that fails today because of a known finding. It does not fail the run; passing is reported as one.
xfail() {
  local id=$1 out
  out=$(t "$@")
  case $out in
    ok\ *) echo "not ok $id passes now: make it an ordinary case (t)" ;;
    *) echo "known ${out#not ok }" | head -n 1 ;;
  esac
}

# Assertions: they print what they saw and return 1.
eq() { [ "$1" = "$2" ] || { printf 'want %q\n got %q\n' "$2" "$1"; return 1; }; }
has() { case $1 in *"$2"*) ;; *) printf 'missing %q in:\n%s\n' "$2" "$1"; return 1 ;; esac; }
hasnt() { case $1 in *"$2"*) printf 'unexpected %q in:\n%s\n' "$2" "$1"; return 1 ;; esac; }
refuses() {
  local out
  if out=$("$@" 2>&1); then printf 'should have failed: %s\n%s\n' "$*" "$out"; return 1; fi
  printf '%s\n' "$out"
}
# Retries a command for about <seconds>.
within() {
  local n=$1 i
  shift
  for ((i = 0; i < n * 2; i++)); do
    "$@" >/dev/null 2>&1 && return 0
    sleep 0.5
  done
  echo "not true after ${n}s: $*"
  "$@"
}
