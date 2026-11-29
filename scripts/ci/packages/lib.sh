# shellcheck shell=bash
# Shared helpers for the real package install checks (phase 5 plan, sections
# 1.1 and 7). Sourced by run-job.sh; never run on its own.
#
# Everything here is written for bash 3.2 and later (macOS /bin/bash) and
# uses only bash and coreutils (no awk, sed, jq, diff or cmp), because the
# nixos/nix image and the Windows runners have little else.

# ---------------------------------------------------------------- guard ----

# ci_refuse prints why and exits 2. Nothing has been changed at that point.
ci_refuse() {
  echo "envmgr-ci: refusing to run: $*" >&2
  echo "envmgr-ci: these scripts install real packages and only run on a throwaway machine:" >&2
  echo "envmgr-ci:   a GitHub-hosted runner (CI=true, GITHUB_ACTIONS=true, RUNNER_ENVIRONMENT=github-hosted)" >&2
  echo "envmgr-ci:   or a container started by scripts/ci/packages/container.sh (marker file)," >&2
  echo "envmgr-ci: and only with ENVMGR_TEST_PACKAGES=1. Never on a developer machine." >&2
  exit 2
}

# The marker the container runner writes inside a new container. Its content
# must equal ENVMGR_CI_MARKER (a random token the runner made), and the
# container engine's own file must exist (/run/.containerenv from podman,
# /.dockerenv from docker).
CI_MARKER_FILE=/run/envmgr-ci/throwaway

# ci_where prints "container", "github-hosted" or nothing.
ci_where() {
  if [ -f "$CI_MARKER_FILE" ] && [ ! -L "$CI_MARKER_FILE" ] && { [ -e /run/.containerenv ] || [ -e /.dockerenv ]; }; then
    local want=${ENVMGR_CI_MARKER:-} got
    got=$(cat "$CI_MARKER_FILE" 2>/dev/null) || got=
    if [ "${#want}" -ge 32 ] && [ "$got" = "$want" ]; then
      echo container
      return
    fi
  fi
  if [ "${CI:-}" = true ] && [ "${GITHUB_ACTIONS:-}" = true ] && [ "${RUNNER_ENVIRONMENT:-}" = github-hosted ]; then
    echo github-hosted
    return
  fi
}

# ci_guard refuses (exit 2) unless ENVMGR_TEST_PACKAGES=1 and this is a
# throwaway machine. Every script that can install anything calls it first.
ci_guard() {
  if [ "${ENVMGR_TEST_PACKAGES:-}" != 1 ]; then
    ci_refuse "ENVMGR_TEST_PACKAGES is not 1"
  fi
  CI_WHERE=$(ci_where)
  if [ -z "$CI_WHERE" ]; then
    ci_refuse "this is not a throwaway environment (no container marker, not a GitHub-hosted runner)"
  fi
  export CI_WHERE
}

# ------------------------------------------------------------- results -----

# RESULTS is the job's results folder (assertions.txt, envmgr outputs, the
# recorded query outputs under verify/).
ci_results_init() {
  RESULTS=${ENVMGR_CI_RESULTS:-}
  if [ -z "$RESULTS" ]; then
    if [ "$CI_WHERE" = container ]; then
      RESULTS=/results
    else
      RESULTS=$(ci_posix "${RUNNER_TEMP:?RUNNER_TEMP is not set}")/envmgr-ci-results/${CI_JOB:?}
    fi
  fi
  mkdir -p "$RESULTS/verify" "$RESULTS/runs"
  : >"$RESULTS/assertions.txt"
  CI_FAILS=0
  echo "job $CI_JOB on $CI_WHERE ($(uname -s) $(uname -m))" >"$RESULTS/job.txt"
}

# ci_result STATUS ID TEXT. STATUS is PASS, FAIL, GAP (could not be checked:
# counts as a failure) or NOTE (information, e.g. a source not exercised).
ci_result() {
  local status=$1 id=$2
  shift 2
  printf '%-4s %-4s %s\n' "$status" "$id" "$*" | tee -a "$RESULTS/assertions.txt"
  case "$status" in
    FAIL | GAP) CI_FAILS=$((CI_FAILS + 1)) ;;
  esac
}

# ci_check ID TEXT COMMAND...: PASS when COMMAND succeeds, else FAIL.
ci_check() {
  local id=$1 text=$2
  shift 2
  if "$@"; then
    ci_result PASS "$id" "$text"
  else
    ci_result FAIL "$id" "$text"
  fi
}

# ci_finish prints the summary and exits 1 when anything failed.
ci_finish() {
  echo "---- $CI_JOB: $CI_FAILS failing assertion(s); results in $RESULTS"
  if [ "$CI_FAILS" -gt 0 ]; then
    exit 1
  fi
  exit 0
}

# ------------------------------------------------------------ running ------

CI_RUN_TIMEOUT=${ENVMGR_CI_RUN_TIMEOUT:-2400}

# ci_run TAG COMMAND...: runs COMMAND with stdin closed and a time limit,
# keeps stdout, stderr and the exit code under runs/TAG.*, and sets
# RUN_EXIT, RUN_OUT and RUN_ERR (file paths). Never fails the script.
ci_run() {
  local tag=$1
  shift
  RUN_OUT=$RESULTS/runs/$tag.stdout
  RUN_ERR=$RESULTS/runs/$tag.stderr
  printf '%q ' "$@" >"$RESULTS/runs/$tag.cmd"
  echo >>"$RESULTS/runs/$tag.cmd"
  echo "+ [$tag] $*" >&2
  set +e
  if command -v timeout >/dev/null 2>&1; then
    timeout "$CI_RUN_TIMEOUT" "$@" </dev/null >"$RUN_OUT" 2>"$RUN_ERR"
  else
    "$@" </dev/null >"$RUN_OUT" 2>"$RUN_ERR"
  fi
  RUN_EXIT=$?
  set -e
  echo "$RUN_EXIT" >"$RESULTS/runs/$tag.exit"
  # The manager output is part of the record: show it in the log too.
  cat "$RUN_ERR" >&2 || true
  echo "  [$tag] exit $RUN_EXIT" >&2
}

# ci_record NAME COMMAND...: records a query's argv, exit code, stdout and
# stderr into verify/NAME.txt (the manager package's [verify] items). Never
# fails the script.
ci_record() {
  local name=$1 f
  shift
  f=$RESULTS/verify/$name.txt
  local code
  set +e
  {
    printf '$'
    printf ' %q' "$@"
    echo
    out=$("$@" </dev/null 2>"$f.err")
    code=$?
    echo "exit: $code"
    echo "--- stdout"
    printf '%s\n' "$out"
    echo "--- stderr"
    cat "$f.err"
  } >"$f" 2>&1
  set -e
  rm -f "$f.err"
}

# ------------------------------------------------- the --json report -------
#
# ASSUMPTION (the command is being written while these checks are): with
# --json, `envmgr packages install` prints install.Report as JSON on stdout,
# that is {"items":[{"name":..,"outcome":..,"manager":..,"reason":..},..],..}
# with the outcome names of install.Outcome.String() ("installed", "present",
# "failed", "needs you", "skipped", "not run", "interrupted"). Manager output
# may share stdout, so the report is taken from the LAST "items" key in the
# output. Item objects are flat (strings and booleans only). If the shape
# changes, only this function changes.

# ci_items FILE prints one "name<TAB>outcome<TAB>manager" line per item.
ci_items() {
  local s rest chunk name outcome manager
  s=$(tr '\r\n' '  ' <"$1")
  case "$s" in
    *'"items"'*) ;;
    *) return 0 ;;
  esac
  rest=${s##*'"items"'}
  local re_name='"name"[[:space:]]*:[[:space:]]*"([^"]*)"'
  local re_out='"outcome"[[:space:]]*:[[:space:]]*"([^"]*)"'
  local re_mgr='"manager"[[:space:]]*:[[:space:]]*"([^"]*)"'
  while :; do
    case "$rest" in
      *'{'*) rest=${rest#*\{} ;;
      *) break ;;
    esac
    chunk=${rest%%\}*}
    name= outcome= manager=
    [[ $chunk =~ $re_name ]] && name=${BASH_REMATCH[1]}
    [[ $chunk =~ $re_out ]] && outcome=${BASH_REMATCH[1]}
    [[ $chunk =~ $re_mgr ]] && manager=${BASH_REMATCH[1]}
    if [ -n "$name" ] && [ -n "$outcome" ]; then
      printf '%s\t%s\t%s\n' "$name" "$outcome" "$manager"
    fi
  done
}

# ci_outcome FILE NAME prints the outcome of item NAME (empty if absent).
ci_outcome() {
  local line n o m
  while IFS= read -r line; do
    n=${line%%$'\t'*}
    o=${line#*$'\t'}
    m=${o#*$'\t'}
    o=${o%%$'\t'*}
    if [ "$n" = "$2" ]; then
      echo "$o"
      return
    fi
  done <<EOF
$(ci_items "$1")
EOF
}

# ci_manager_of FILE NAME prints the manager of item NAME.
ci_manager_of() {
  local line n rest
  while IFS= read -r line; do
    n=${line%%$'\t'*}
    rest=${line#*$'\t'}
    if [ "$n" = "$2" ]; then
      echo "${rest#*$'\t'}"
      return
    fi
  done <<EOF
$(ci_items "$1")
EOF
}

# ------------------------------------------------------------- helpers -----

# ci_posix PATH: a Windows path as Git Bash sees it; others unchanged.
ci_posix() {
  if command -v cygpath >/dev/null 2>&1; then cygpath -u "$1"; else echo "$1"; fi
}

# ci_native PATH: the path as envmgr (a native program) needs it.
ci_native() {
  if command -v cygpath >/dev/null 2>&1; then cygpath -w "$1"; else echo "$1"; fi
}

# ci_same A B: two files have the same bytes (no cmp/diff in every image).
ci_same() {
  [ -f "$1" ] && [ -f "$2" ] && [ "$(cksum <"$1")" = "$(cksum <"$2")" ]
}

# ci_version BINARY prints the first line of `BINARY --version`.
ci_version() {
  local out
  out=$("$1" --version 2>&1 </dev/null) || return 1
  printf '%s\n' "${out%%$'\n'*}"
}

# ci_first_bin NAME... prints the first NAME found on PATH.
ci_first_bin() {
  local b
  for b in "$@"; do
    if command -v "$b" >/dev/null 2>&1; then
      echo "$b"
      return 0
    fi
  done
  return 1
}

# ci_random prints 32 hex characters.
ci_random() {
  od -An -tx1 -N16 /dev/urandom | tr -d ' \n'
}
