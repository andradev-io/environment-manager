# shellcheck shell=bash
# The assertions every install job runs (phase 5 plan, section 1.1):
#   I1 install --yes exits 0, then each binary runs with --version
#   I2 a second run exits 0 and starts no install command
#   I3 one good and one non-existent id: good installed, bad failed, exit 1
#   I4 something installed beforehand without envmgr is present, same version
#   I5 --print and --plan change nothing
#   I6 apt: an id holding '.' that apt-get would read as a regex installs nothing
#   I7 dnf, pacman: a group name and a provides-only name install nothing
# I6 and I7 run the REAL preflight: envmgr asks apt-cache / dnf repoquery /
# pacman -Si before any install. The job uses the probe build, where every
# preflight counts as proven; since apt, dnf and pacman were proven with these
# jobs (2026-11-29) the normal build runs the same preflight.
# Sourced by run-job.sh after ci_guard, ci_results_init and mgr_init.

FIXTURE_NAMES="jq ripgrep fd bat"

# suite_setup makes the fixture folder and envmgr home, outside any
# registered dotfiles repository (so no approval applies), and picks the
# envmgr build.
suite_setup() {
  local base
  if [ "$CI_WHERE" = container ]; then
    base=/tmp/envmgr-ci
  else
    base=$(ci_posix "${RUNNER_TEMP:?}")/envmgr-ci-$CI_JOB
  fi
  WORK=$base
  rm -rf "$WORK"
  mkdir -p "$WORK/fixture" "$WORK/home"
  FIX=$WORK/fixture/packages.yaml
  EHOME=$WORK/home
  BIN=$(ci_bin "$MGR_BUILD")
  [ -x "$BIN" ] || { ci_result GAP setup "no envmgr build $BIN"; ci_finish; }
  ci_record "envmgr-version" "$BIN" version
}

# ci_bin NAME: the envmgr build NAME in the binaries folder.
ci_bin() {
  local dir
  dir=$(ci_posix "${ENVMGR_CI_BIN_DIR:-/opt/envmgr-ci/bin}")
  if [ -f "$dir/$1.exe" ]; then echo "$dir/$1.exe"; else echo "$dir/$1"; fi
}

# suite_fixture writes the package file. Extra groups for I3, I6, I7 and
# the lite jobs map ids with the manager keys (allowed: --file is Private).
suite_fixture() {
  {
    echo "version: 1"
    echo "description: envmgr install checks"
    echo "prefer:"
    echo "  $MGR_OS: [$MGR]"
    echo "groups:"
    echo "  ci: [jq, ripgrep, fd, bat, wget]"
    echo "  i3:"
    echo "    - unzip"
    echo "    - envmgr-ci-ghost: {$MGR: $MGR_GHOST, binaries: [envmgr-ci-ghost]}"
    echo "  i6:"
    echo "    - envmgr-ci-regex: {apt: c.rl, binaries: [envmgr-ci-none]}"
    if [ -n "${I7_GROUP:-}" ]; then
      echo "  i7:"
      echo "    - envmgr-ci-group: {$MGR: $I7_GROUP, binaries: [envmgr-ci-none]}"
      echo "    - envmgr-ci-provides: {$MGR: $I7_PROVIDES, binaries: [envmgr-ci-none]}"
    fi
    if [ -n "${LITE_GROUP:-}" ]; then
      echo "  lite:"
      printf '%s\n' "$LITE_GROUP"
    fi
  } >"$FIX"
  cp "$FIX" "$RESULTS/fixture.yaml"
}

# suite_install TAG GROUP [FLAG...]: envmgr packages install --yes --json.
suite_install() {
  local tag=$1 group=$2
  shift 2
  ci_run "$tag" env "ENVMGR_HOME=$(ci_native "$EHOME")" "$BIN" packages install \
    --file "$(ci_native "$FIX")" --group "$group" --yes --json --no-save \
    ${MGR_FLAGS[@]+"${MGR_FLAGS[@]}"} "$@"
}

# suite_state NAME: package-list snapshot and log count into WORK/NAME.*.
suite_state() {
  mgr_snapshot "$WORK/$1.snap"
  mgr_log "$WORK/$1.log"
}

# suite_unchanged A B: snapshots and log counts equal.
suite_unchanged() {
  ci_same "$WORK/$1.snap" "$WORK/$2.snap" && ci_same "$WORK/$1.log" "$WORK/$2.log"
}

# suite_not_refused CODE: an exit code of 0, 1 or 3 (2 is a refusal).
suite_not_refused() {
  case "$1" in 0 | 1 | 3) return 0 ;; esac
  return 1
}

# suite_same_text A B: both non-empty and equal.
suite_same_text() {
  [ -n "$1" ] && [ "$1" = "$2" ]
}

# suite_bin_runs NAME: one of NAME's binaries runs with --version.
suite_bin_runs() {
  local b v
  # shellcheck disable=SC2046
  b=$(ci_first_bin $(mgr_bins "$1")) || return 1
  # Info-ZIP unzip has no --version (it exits 10); -v prints the version.
  if [ "$b" = unzip ]; then
    v=$(unzip -v 2>&1 </dev/null) || return 1
    v=${v%%$'\n'*}
  else
    v=$(ci_version "$b") || return 1
  fi
  echo "  $1: $b: $v" >&2
}

suite_probe_note() {
  if grep -q envmgr_preflightprobe "$RUN_ERR" "$RUN_OUT" 2>/dev/null; then
    ci_result NOTE "$1" "the probe-build warning was shown (real preflight in use)"
  else
    ci_result NOTE "$1" "no probe-build warning seen in the output"
  fi
}

# --------------------------------------------------------------- I6 --------
suite_i6() {
  suite_state i6-before
  suite_install i6 i6 --refresh
  suite_state i6-after
  ci_check I6 "exit 1 for the regex-looking id (got $RUN_EXIT)" [ "$RUN_EXIT" = 1 ]
  local o
  o=$(ci_outcome "$RUN_OUT" envmgr-ci-regex)
  ci_check I6 "envmgr-ci-regex (apt id c.rl) is failed (got '${o:-none}')" [ "$o" = failed ]
  ci_check I6 "nothing installed (dpkg list and dpkg.log unchanged)" suite_unchanged i6-before i6-after
  suite_probe_note I6
  mgr_record i6
  if grep -qi regex "$RESULTS/verify/i6-apt-get-simulate-regex-id.txt" 2>/dev/null; then
    ci_result NOTE I6 "apt-get -s install c.rl does read it as a regex here (see verify/), so the refusal mattered"
  else
    ci_result NOTE I6 "apt-get -s install c.rl did not mention a regex here (see verify/)"
  fi
}

# --------------------------------------------------------------- I7 --------
suite_i7() {
  suite_state i7-before
  suite_install i7 i7
  suite_state i7-after
  ci_check I7 "exit 1 for a group and a provides-only name (got $RUN_EXIT)" [ "$RUN_EXIT" = 1 ]
  local o
  o=$(ci_outcome "$RUN_OUT" envmgr-ci-group)
  ci_check I7 "group '$I7_GROUP' is failed (got '${o:-none}')" [ "$o" = failed ]
  o=$(ci_outcome "$RUN_OUT" envmgr-ci-provides)
  ci_check I7 "provides-only '$I7_PROVIDES' is failed (got '${o:-none}')" [ "$o" = failed ]
  ci_check I7 "nothing installed (package list and log unchanged)" suite_unchanged i7-before i7-after
  suite_probe_note I7
}

# --------------------------------------------------------------- I5 --------
suite_i5() {
  suite_state i5-before
  ci_run i5-plan env "ENVMGR_HOME=$(ci_native "$EHOME")" "$BIN" packages install \
    --file "$(ci_native "$FIX")" --group ci --plan ${MGR_FLAGS[@]+"${MGR_FLAGS[@]}"}
  local plan_exit=$RUN_EXIT
  ci_run i5-print env "ENVMGR_HOME=$(ci_native "$EHOME")" "$BIN" packages install \
    --file "$(ci_native "$FIX")" --group ci --print ${MGR_FLAGS[@]+"${MGR_FLAGS[@]}"}
  local print_exit=$RUN_EXIT
  suite_state i5-after
  ci_check I5 "--plan and --print changed nothing" suite_unchanged i5-before i5-after
  ci_check I5 "--plan was not refused (exit $plan_exit)" suite_not_refused "$plan_exit"
  ci_check I5 "--print was not refused (exit $print_exit)" suite_not_refused "$print_exit"
}

# ------------------------------------------------------------ I4 + I1 ------
suite_i1() {
  local refresh=()
  [ "$MGR" = apt ] && refresh=(--refresh)
  mgr_preinstall wget
  local before_ver after_ver
  before_ver=$(ci_version wget) || before_ver=
  ci_result NOTE I4 "wget installed without envmgr: ${before_ver:-version unknown}"

  suite_install i1 ci ${refresh[@]+"${refresh[@]}"}
  I1_OUT=$RUN_OUT
  ci_check I1 "install --yes exits 0 (got $RUN_EXIT)" [ "$RUN_EXIT" = 0 ]
  local n o m installed=0
  for n in $FIXTURE_NAMES; do
    o=$(ci_outcome "$I1_OUT" "$n")
    m=$(ci_manager_of "$I1_OUT" "$n")
    case "$o" in
      installed)
        installed=$((installed + 1))
        ci_check I1 "$n installed by $MGR (manager '$m')" [ "$m" = "$MGR" ]
        ;;
      present) ci_result NOTE I1 "$n was already present: this source was not exercised" ;;
      *) ci_result FAIL I1 "$n outcome '${o:-none}'" ;;
    esac
    ci_check I1 "$n runs with --version ($(mgr_bins "$n"))" suite_bin_runs "$n"
  done
  ci_check I1 "at least one fixture package was really installed ($installed)" [ "$installed" -ge 1 ]

  o=$(ci_outcome "$I1_OUT" wget)
  ci_check I4 "wget (installed beforehand) is present (got '${o:-none}')" [ "$o" = present ]
  after_ver=$(ci_version wget) || after_ver=
  ci_check I4 "wget left at its version ($after_ver)" suite_same_text "$before_ver" "$after_ver"
}

# --------------------------------------------------------------- I2 --------
suite_i2() {
  local group=${1:-ci} names=${2:-"$FIXTURE_NAMES wget"}
  suite_state i2-before
  suite_install i2 "$group"
  suite_state i2-after
  ci_check I2 "second run exits 0 (got $RUN_EXIT)" [ "$RUN_EXIT" = 0 ]
  local n o
  for n in $names; do
    o=$(ci_outcome "$RUN_OUT" "$n")
    ci_check I2 "$n present on the second run (got '${o:-none}')" [ "$o" = present ]
  done
  ci_check I2 "no install command ran (package list and log unchanged)" suite_unchanged i2-before i2-after
}

# --------------------------------------------------------------- I3 --------
suite_i3() {
  suite_install i3 i3
  ci_check I3 "one bad id gives exit 1 (got $RUN_EXIT)" [ "$RUN_EXIT" = 1 ]
  local o
  o=$(ci_outcome "$RUN_OUT" unzip)
  case "$o" in
    installed) ci_result PASS I3 "unzip installed next to the bad id" ;;
    present) ci_result NOTE I3 "unzip was already present: install next to a failure not exercised" ;;
    *) ci_result FAIL I3 "unzip outcome '${o:-none}'" ;;
  esac
  ci_check I3 "unzip runs" suite_bin_runs unzip
  o=$(ci_outcome "$RUN_OUT" envmgr-ci-ghost)
  ci_check I3 "the non-existent id is failed (got '${o:-none}')" [ "$o" = failed ]
}

# suite_full runs I6/I7 (where they apply), I5, I4+I1, I2, I3.
suite_full() {
  suite_setup
  mgr_prepare
  case "$MGR" in
    dnf)
      I7_GROUP=development-tools
      I7_PROVIDES=wget
      ;;
    pacman)
      I7_GROUP=$(suite_pacman_group)
      I7_PROVIDES=sh
      PACMAN_GROUP=$I7_GROUP
      if [ -z "$I7_GROUP" ]; then
        ci_result GAP I7 "no pacman group found that is not also a package name"
      fi
      ;;
  esac
  suite_fixture
  mgr_record before
  [ "$MGR" = apt ] && suite_i6
  [ -n "${I7_GROUP:-}" ] && suite_i7
  suite_i5
  suite_i1
  suite_i2
  suite_i3
  mgr_record after
}

# suite_pacman_group: the first sync-database group whose name is not also
# a package (so -Si can only answer for the group).
suite_pacman_group() {
  local line g seen=
  while IFS= read -r line; do
    g=${line%% *}
    case " $seen " in *" $g "*) continue ;; esac
    seen="$seen $g"
    if ! pacman -Si -- "$g" >/dev/null 2>&1; then
      echo "$g"
      return
    fi
  done <<EOF
$(pacman -Sg 2>/dev/null)
EOF
}

# suite_lite NAMES CHECK: I1 and I2 only (brew on Linux, flatpak). LITE_GROUP
# must hold the group's item lines; CHECK NAME tells whether NAME works.
suite_lite() {
  local names=$1 check=$2
  suite_setup
  mgr_prepare
  suite_fixture
  mgr_record before
  suite_install i1 lite
  ci_check I1 "install --yes exits 0 (got $RUN_EXIT)" [ "$RUN_EXIT" = 0 ]
  local n o m installed=0
  for n in $names; do
    o=$(ci_outcome "$RUN_OUT" "$n")
    m=$(ci_manager_of "$RUN_OUT" "$n")
    case "$o" in
      installed)
        installed=$((installed + 1))
        ci_check I1 "$n installed by $MGR (manager '$m')" [ "$m" = "$MGR" ]
        ;;
      present) ci_result NOTE I1 "$n was already present: this source was not exercised" ;;
      *) ci_result FAIL I1 "$n outcome '${o:-none}'" ;;
    esac
    ci_check I1 "$n works" "$check" "$n"
  done
  ci_check I1 "at least one package was really installed ($installed)" [ "$installed" -ge 1 ]
  suite_i2 lite "$names"
  mgr_record after
}
