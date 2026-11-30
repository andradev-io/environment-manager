#!/usr/bin/env bash
# Runs one real package install check (phase 5 plan, section 1.1) on a
# THROWAWAY machine and prints a result per assertion.
#
#   ENVMGR_TEST_PACKAGES=1 bash scripts/ci/packages/run-job.sh <job>
#
# It refuses (exit 2, nothing changed) unless ENVMGR_TEST_PACKAGES=1 and the
# machine is a GitHub-hosted runner or a container started by container.sh
# (see lib.sh, ci_guard). Never run it on a developer machine.
#
# Jobs:
#   apt-debian apt-ubuntu dnf pacman nix          (containers, as root: I1-I7)
#   brew choco scoop winget                       (macOS / Windows runners: I1-I5)
#   brew-linux flatpak                            (Ubuntu runner: I1, I2)
#   sudo-allowed sudo-password                    (Ubuntu container)
#   gopass-debian gopass-ubuntu                   (no install command; exit 1, or 3 when git is present)
#   gopass-dnf gopass-pacman gopass-nix gopass-brew gopass-choco gopass-scoop
#                                                 (secrets install, then the real-gopass test)
#   sweep-apt sweep-dnf sweep-pacman sweep-nix sweep-brew   (weekly catalog sweep)
#
# Binaries come from ENVMGR_CI_BIN_DIR (default /opt/envmgr-ci/bin):
# envmgr, envmgr-probe and envmgr-catalogci, built by build-binaries.sh.
# Results go to ENVMGR_CI_RESULTS (default /results in a container,
# $RUNNER_TEMP/envmgr-ci-results/<job> on a runner). Exit 0 when every
# assertion passed, 1 when any failed or could not be checked, 2 refused.
set -eo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=lib.sh
. "$here/lib.sh"

ci_guard

CI_JOB=${1:-}
case "$CI_JOB" in
  "" | -h | --help)
    echo "usage: run-job.sh <job> (see the header of this file)" >&2
    exit 2
    ;;
esac
# Only known jobs; checked before anything is written.
case "$CI_JOB" in
  apt-debian | apt-ubuntu | dnf | pacman | nix | brew | choco | scoop | winget | brew-linux | flatpak) ;;
  sudo-allowed | sudo-password | gopass-debian | gopass-ubuntu) ;;
  gopass-dnf | gopass-pacman | gopass-nix | gopass-brew | gopass-choco | gopass-scoop) ;;
  sweep-apt | sweep-dnf | sweep-pacman | sweep-nix | sweep-brew) ;;
  *)
    echo "envmgr-ci: unknown job '$CI_JOB'" >&2
    exit 2
    ;;
esac
export CI_JOB

# shellcheck source=managers.sh
. "$here/managers.sh"
# shellcheck source=suite.sh
. "$here/suite.sh"

ci_results_init

# ---------------------------------------------------------------- sudo -----

SUDO_USER_NAME=envmgrci

# job_sudo MODE: MODE allowed (NOPASSWD) or password (a password nobody
# knows, stdin closed, --yes). envmgr runs as a normal user; the CI script
# (root) installs sudo and writes the rule.
job_sudo() {
  local mode=$1
  [ "$(id -u)" = 0 ] || { ci_result GAP setup "the sudo jobs start as root in a container"; ci_finish; }
  mgr_init apt
  suite_setup
  export DEBIAN_FRONTEND=noninteractive
  apt-get update
  apt-get install -y --no-install-recommends sudo
  id "$SUDO_USER_NAME" >/dev/null 2>&1 || useradd -m -s /bin/bash "$SUDO_USER_NAME"
  local rule
  if [ "$mode" = allowed ]; then
    rule="$SUDO_USER_NAME ALL=(ALL:ALL) NOPASSWD: ALL"
  else
    printf '%s:%s\n' "$SUDO_USER_NAME" "$(ci_random)" | chpasswd
    rule="$SUDO_USER_NAME ALL=(ALL:ALL) ALL"
  fi
  # loglinelen=0: sudo otherwise wraps long log lines and the greps miss them.
  printf 'Defaults:%s logfile=/var/log/sudo-envmgrci.log, loglinelen=0\nDefaults:%s !lecture\n%s\n' \
    "$SUDO_USER_NAME" "$SUDO_USER_NAME" "$rule" >/etc/sudoers.d/envmgrci
  chmod 0440 /etc/sudoers.d/envmgrci
  visudo -cf /etc/sudoers.d/envmgrci
  : >/var/log/sudo-envmgrci.log

  # The fixture and envmgr home belong to the user.
  suite_fixture
  chmod -R a+rX "$WORK"
  EHOME=/home/$SUDO_USER_NAME/.envmgr-ci
  runuser -u "$SUDO_USER_NAME" -- mkdir -p "$EHOME"

  # A command prefix, not a function: ci_run runs it under timeout.
  local as_user=(runuser -u "$SUDO_USER_NAME" -- env -i "HOME=/home/$SUDO_USER_NAME" "USER=$SUDO_USER_NAME"
    "LOGNAME=$SUDO_USER_NAME" LANG=C.UTF-8 "ENVMGR_HOME=$EHOME"
    PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin)
  ci_record sudo-n-l-apt-get "${as_user[@]}" /usr/bin/sudo -n -l -- /usr/bin/apt-get install --no-remove -y -- jq

  suite_state before
  if [ "$mode" = allowed ]; then
    ci_run sudo-allowed "${as_user[@]}" "$BIN" packages install --file "$FIX" --group ci --yes --json --no-save --refresh
  else
    ci_run sudo-password "${as_user[@]}" "$BIN" packages install --file "$FIX" --group ci --yes --json --no-save
  fi
  suite_state after
  cp /var/log/sudo-envmgrci.log "$RESULTS/sudo.log" || true
  local installs updates
  installs=$(grep -c 'COMMAND=/usr/bin/apt-get install' /var/log/sudo-envmgrci.log || true)
  updates=$(grep -c 'COMMAND=/usr/bin/apt-get update' /var/log/sudo-envmgrci.log || true)
  local n o
  if [ "$mode" = allowed ]; then
    ci_check S1 "install --yes as a user with NOPASSWD sudo exits 0 (got $RUN_EXIT)" [ "$RUN_EXIT" = 0 ]
    for n in $FIXTURE_NAMES wget; do
      o=$(ci_outcome "$RUN_OUT" "$n")
      ci_check I1 "$n installed (got '${o:-none}')" [ "$o" = installed ]
      ci_check I1 "$n runs with --version" suite_bin_runs "$n"
    done
    ci_check S2 "the installs went through sudo ($installs apt-get install lines in sudo's log)" [ "$installs" -ge 1 ]
    ci_check S2 "--refresh went through sudo ($updates apt-get update lines)" [ "$updates" -ge 1 ]
  else
    ci_check P1 "a password requirement with stdin closed exits 3 (got $RUN_EXIT; 124 means it hung)" [ "$RUN_EXIT" = 3 ]
    for n in $FIXTURE_NAMES wget; do
      o=$(ci_outcome "$RUN_OUT" "$n")
      ci_check P2 "$n needs a person (got '${o:-none}')" [ "$o" = "needs you" ]
    done
    ci_check P3 "nothing installed (dpkg list and dpkg.log unchanged)" suite_unchanged before after
    ci_check P3 "no apt-get install ran through sudo ($installs)" [ "$installs" = 0 ]
  fi
}

# ------------------------------------------------------------- gopass ------

# job_gopass_debian: on Debian and Ubuntu envmgr never installs gopass with
# apt (the apt package of that name is another tool). The normal build is
# used. Its apt preflight is proven, so git is apt's; but the CI script never
# refreshes apt here, and in a fresh container without package lists the
# exact-name check cannot find git, so nothing installs: git fails (exit 1),
# or is present already if the image has it (exit 3, gopass still manual).
job_gopass_debian() {
  MGR_BUILD=envmgr
  MGR=apt MGR_OS=linux
  suite_setup
  local git_before=absent want=1 git_want=failed
  if ! suite_no_dpkg git; then git_before=installed want=3 git_want=present; fi
  suite_state before
  ci_run gopass-secrets-install env "ENVMGR_HOME=$EHOME" "$BIN" secrets install --yes
  suite_state after
  ci_check G1 "secrets install --yes exits $want with git $git_before beforehand (got $RUN_EXIT)" [ "$RUN_EXIT" = "$want" ]
  ci_check G2 "no install command ran (dpkg list and dpkg.log unchanged)" suite_unchanged before after
  ci_check G3 "the manual instructions are shown (gopass.pw)" grep -q 'gopass\.pw' "$RUN_OUT" "$RUN_ERR"
  ci_check G4 "no gopass package installed" suite_no_dpkg gopass
  ci_check G5 "gopass is reported as needing you" grep -Eq '^[[:space:]]+needs you[[:space:]]+gopass[[:space:]]' "$RUN_ERR"
  ci_check G5 "git is reported as $git_want" grep -Eq "^[[:space:]]+$git_want[[:space:]]+git[[:space:]]" "$RUN_ERR"
  ci_check G6 "no apt install of gopass was planned" suite_no_apt_gopass
}

# suite_no_apt_gopass: no apt-get install command for gopass in the output.
suite_no_apt_gopass() {
  ! grep -Eq 'apt-get install .*-- gopass([[:space:]]|$)' "$RUN_OUT" "$RUN_ERR"
}

suite_no_dpkg() {
  local st
  st=$(dpkg-query -W '--showformat=${db:Status-Status}' -- "$1" 2>/dev/null) || return 0
  [ "$st" != installed ]
}

# job_gopass MANAGER: secrets install --yes --via MANAGER --no-gpg (the
# real-gopass test uses age), then gopass --version >= 1.17.0, then the
# sandboxed real-gopass test against that binary when the Go tree and the
# source are mounted (ENVMGR_CI_SRC).
job_gopass() {
  mgr_init "$1"
  suite_setup
  mgr_prepare
  ci_run gopass-secrets-install env "ENVMGR_HOME=$(ci_native "$EHOME")" "$BIN" secrets install \
    --yes --no-gpg --via "$MGR" ${MGR_FLAGS[@]+"${MGR_FLAGS[@]}"}
  ci_check G1 "secrets install --yes --via $MGR exits 0 (got $RUN_EXIT)" [ "$RUN_EXIT" = 0 ]
  hash -r
  local v
  v=$(ci_version gopass) || v=
  ci_record gopass-version gopass --version
  ci_check G2 "gopass --version is 1.17.0 or newer ('$v')" suite_gopass_new_enough "$v"
  if [ -n "${ENVMGR_CI_SRC:-}" ]; then
    suite_realgopass
  else
    ci_result GAP G3 "the real-gopass test needs ENVMGR_CI_SRC (source tree) and Go"
  fi
}

suite_gopass_new_enough() {
  local re='([0-9]+)\.([0-9]+)\.([0-9]+)'
  [[ $1 =~ $re ]] || return 1
  local a=${BASH_REMATCH[1]} b=${BASH_REMATCH[2]}
  [ "$a" -gt 1 ] || { [ "$a" = 1 ] && [ "$b" -ge 17 ]; }
}

# suite_realgopass: ci.yml's sandboxed real-gopass test, against the gopass
# found on PATH now (the one envmgr just installed).
suite_realgopass() {
  if [ -d /opt/envmgr-ci/go/bin ]; then
    PATH=/opt/envmgr-ci/go/bin:$PATH
    export GOROOT=/opt/envmgr-ci/go GOMODCACHE=/opt/envmgr-ci/gomod GOCACHE=/tmp/envmgr-ci-gocache
    export GOFLAGS='-buildvcs=false -mod=readonly' GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0
  fi
  ci_record realgopass-which-gopass command -v gopass
  (cd "$ENVMGR_CI_SRC" && ENVMGR_TEST_GOPASS=1 go test -count=1 -v ./internal/secrets/realgopass) \
    >"$RESULTS/runs/realgopass.out" 2>&1 && RUN_EXIT=0 || RUN_EXIT=$?
  cat "$RESULTS/runs/realgopass.out" >&2 || true
  ci_check G3 "the sandboxed real-gopass test passes against that gopass (exit $RUN_EXIT)" [ "$RUN_EXIT" = 0 ]
}

# -------------------------------------------------------------- sweep ------

# job_sweep MANAGER: every built-in entry with a source for MANAGER, one
# install each (envmgr-catalogci --via MANAGER --catalog index.json, as catalog
# CI will run it), then one of its binaries must exist. Results per entry.
job_sweep() {
  mgr_init "$1"
  MGR_BUILD=envmgr-catalogci
  suite_setup
  mgr_prepare
  # The catalog CI build allows --yes --catalog only when CI=true.
  export CI=true
  local cat
  cat=$(ci_posix "${ENVMGR_CI_BIN_DIR:-/opt/envmgr-ci/bin}")/catalog
  [ -f "$cat/index.json" ] || { ci_result GAP sweep "no catalog copy in $cat"; ci_finish; }
  local refresh=()
  [ "$MGR" = apt ] && refresh=(--refresh)
  local f name bins o
  for f in "$cat"/packages/*.yaml; do
    name=${f##*/}
    name=${name%.yaml}
    bins=$(sweep_bins "$f" "$MGR") || continue
    ci_run "sweep-$name" env "ENVMGR_HOME=$(ci_native "$EHOME")" "$BIN" packages install "$name" \
      --via "$MGR" --yes --accept-agreements --catalog "$(ci_native "$cat/index.json")" --json \
      ${MGR_FLAGS[@]+"${MGR_FLAGS[@]}"} ${refresh[@]+"${refresh[@]}"}
    refresh=()
    o=$(ci_outcome "$RUN_OUT" "$name")
    hash -r
    case "$o" in
      installed)
        if [ -z "$bins" ]; then
          ci_result PASS "$name" "installed (no binary listed)"
        elif ci_first_bin $bins >/dev/null; then
          ci_result PASS "$name" "installed; binary found ($bins)"
        else
          ci_result FAIL "$name" "installed but none of ($bins) is on PATH"
        fi
        ;;
      present) ci_result NOTE "$name" "present already: not install-tested with $MGR" ;;
      *) ci_result FAIL "$name" "outcome '${o:-none}', exit $RUN_EXIT (runs/sweep-$name.*)" ;;
    esac
  done
}

# sweep_bins FILE MANAGER prints the binaries of the source for MANAGER (its
# own binaries list, else the package's); fails when there is no source.
sweep_bins() {
  local line top= src= found=
  local re_bins='binaries:[[:space:]]*\[([^]]*)\]'
  while IFS= read -r line; do
    case "$line" in
      "binaries:"*) [[ $line =~ $re_bins ]] && top=${BASH_REMATCH[1]} ;;
      "  $2:"*)
        found=1
        [[ $line =~ $re_bins ]] && src=${BASH_REMATCH[1]}
        ;;
    esac
  done <"$1"
  [ -n "$found" ] || return 1
  local b=${src:-$top}
  echo "${b//,/ }"
}

# ---------------------------------------------------------------- prep -----

# Scoop is installed by the CI script (never by envmgr) from a pinned commit
# of its installer. The runner is elevated, which the installer refuses
# without -RunAsAdmin.
SCOOP_INSTALLER_COMMIT=1e2f334083d609986d8c8bc9e31ae8e87c39fab4
prep_scoop() {
  if command -v scoop >/dev/null 2>&1 || [ -d "$(cygpath -u "$USERPROFILE")/scoop/shims" ]; then
    return
  fi
  local f
  f=$(cygpath -u "$RUNNER_TEMP")/scoop-install.ps1
  curl -fsSL --retry 3 -o "$f" \
    "https://raw.githubusercontent.com/ScoopInstaller/Install/$SCOOP_INSTALLER_COMMIT/install.ps1"
  mgr_ps "& '$(cygpath -w "$f")' -RunAsAdmin"
  mgr_windows_path
}

# Flatpak and Flathub are added by the CI script (never by envmgr), in the
# user's scope: a system install by a normal user would need polkit, and
# envmgr refuses to run under sudo.
FLATPAK_APP=org.gnome.Calculator
prep_flatpak() {
  sudo apt-get update
  sudo DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends flatpak
  flatpak remote-add --user --if-not-exists flathub https://dl.flathub.org/repo/flathub.flatpakrepo
}

flatpak_works() { flatpak info --user -- "$FLATPAK_APP" >/dev/null 2>&1; }

# ---------------------------------------------------------------- main -----

case "$CI_JOB" in
  apt-debian | apt-ubuntu) mgr_init apt && suite_full ;;
  dnf | pacman | nix) mgr_init "$CI_JOB" && suite_full ;;
  brew)
    mgr_init brew
    suite_full
    ;;
  choco) mgr_init choco && suite_full ;;
  scoop)
    prep_scoop
    mgr_init scoop
    suite_full
    ;;
  winget)
    mgr_init winget
    if ! command -v winget >/dev/null 2>&1; then
      ci_result GAP winget "winget is not available on this runner: run the manual winget script (plan 1.2)"
      ci_finish
    fi
    suite_full
    ;;
  brew-linux)
    mgr_init brew
    if ! command -v brew >/dev/null 2>&1; then
      ci_result GAP brew "Homebrew is not preinstalled on this runner"
      ci_finish
    fi
    LITE_GROUP='    - ripgrep
    - fd
    - bat'
    suite_lite "ripgrep fd bat" suite_bin_runs
    ;;
  flatpak)
    prep_flatpak
    mgr_init flatpak
    LITE_GROUP="    - envmgr-ci-flat: {flatpak: $FLATPAK_APP}"
    suite_lite envmgr-ci-flat flatpak_works
    ;;
  sudo-allowed) job_sudo allowed ;;
  sudo-password) job_sudo password ;;
  gopass-debian | gopass-ubuntu) job_gopass_debian ;;
  gopass-dnf | gopass-pacman | gopass-nix | gopass-brew | gopass-choco)
    job_gopass "${CI_JOB#gopass-}"
    ;;
  gopass-scoop)
    prep_scoop
    job_gopass scoop
    ;;
  sweep-apt | sweep-dnf | sweep-pacman | sweep-nix | sweep-brew)
    job_sweep "${CI_JOB#sweep-}"
    ;;
  *)
    echo "envmgr-ci: unknown job $CI_JOB" >&2
    exit 2
    ;;
esac

ci_finish
