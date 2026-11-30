#!/usr/bin/env bash
# Tests that the install-check scripts refuse to run outside a throwaway
# environment. Safe on any machine: every case uses a job name that does not
# exist, so even a broken guard could only reach "unknown job"; the test
# fails unless the refusal itself is what stopped the script. Also checks
# that the refusals write nothing (no results folder).
#
#   bash scripts/ci/packages/guard-test.sh
#
# Run it with ENVMGR_TEST_PACKAGES unset (it clears it for every case anyway).
set -uo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fails=0
cases=0

# expect_refusal NAME VAR=VALUE... -- runs run-job.sh with only those
# variables (plus PATH and a temp HOME) and expects exit 2 with the refusal.
expect_refusal() {
  local name=$1
  shift
  cases=$((cases + 1))
  local res=$tmp/results-$cases
  env -i PATH="$PATH" HOME="$tmp/home" ENVMGR_CI_RESULTS="$res" "$@" \
    bash "$here/run-job.sh" envmgr-guard-test >"$tmp/out" 2>"$tmp/err"
  local code=$?
  if [ "$code" = 2 ] && grep -q 'refusing to run' "$tmp/err" && [ ! -e "$res" ]; then
    echo "ok    $name"
  else
    echo "FAIL  $name (exit $code)"
    sed 's/^/      /' "$tmp/err"
    fails=$((fails + 1))
  fi
}

mkdir -p "$tmp/home"
gh=(CI=true GITHUB_ACTIONS=true RUNNER_ENVIRONMENT=github-hosted RUNNER_TEMP="$tmp/runner")
tok=0123456789abcdef0123456789abcdef

expect_refusal "nothing set"
expect_refusal "ENVMGR_TEST_PACKAGES unset on a GitHub-hosted runner" "${gh[@]}"
expect_refusal "ENVMGR_TEST_PACKAGES=0 on a GitHub-hosted runner" ENVMGR_TEST_PACKAGES=0 "${gh[@]}"
expect_refusal "ENVMGR_TEST_PACKAGES=yes (only 1 counts)" ENVMGR_TEST_PACKAGES=yes "${gh[@]}"
expect_refusal "ENVMGR_TEST_PACKAGES=1 alone" ENVMGR_TEST_PACKAGES=1
expect_refusal "ENVMGR_TEST_PACKAGES=1 CI=true" ENVMGR_TEST_PACKAGES=1 CI=true
expect_refusal "CI=true GITHUB_ACTIONS=true without RUNNER_ENVIRONMENT" ENVMGR_TEST_PACKAGES=1 CI=true GITHUB_ACTIONS=true
expect_refusal "a self-hosted runner" ENVMGR_TEST_PACKAGES=1 CI=true GITHUB_ACTIONS=true RUNNER_ENVIRONMENT=self-hosted
expect_refusal "GITHUB_ACTIONS without CI=true" ENVMGR_TEST_PACKAGES=1 GITHUB_ACTIONS=true RUNNER_ENVIRONMENT=github-hosted
expect_refusal "a marker token but no marker file" ENVMGR_TEST_PACKAGES=1 ENVMGR_CI_MARKER=$tok

# The marker file is fixed at /run/envmgr-ci/throwaway. If this machine has
# one (it should not), say so: the cases above still had no matching token.
if [ -e /run/envmgr-ci/throwaway ]; then
  echo "note  /run/envmgr-ci/throwaway exists on this machine; it is only made inside containers"
fi

# The host-side launchers refuse too (before anything is started).
cases=$((cases + 1))
if env -i PATH="$PATH" HOME="$tmp/home" bash "$here/container.sh" run --bin-dir "$tmp" --results "$tmp/r" apt-debian >/dev/null 2>"$tmp/err"; then
  echo "FAIL  container.sh run without ENVMGR_TEST_PACKAGES started"; fails=$((fails + 1))
elif grep -q 'refusing to run' "$tmp/err" && [ ! -e "$tmp/r" ]; then
  echo "ok    container.sh run without ENVMGR_TEST_PACKAGES"
else
  echo "FAIL  container.sh run without ENVMGR_TEST_PACKAGES:"; sed 's/^/      /' "$tmp/err"; fails=$((fails + 1))
fi
if command -v podman >/dev/null 2>&1; then
  cases=$((cases + 1))
  if env -i PATH="$PATH" HOME="$tmp/home" bash "$here/local-podman.sh" run --bin-dir "$tmp" >/dev/null 2>"$tmp/err"; then
    echo "FAIL  local-podman.sh run without ENVMGR_TEST_PACKAGES started"; fails=$((fails + 1))
  elif grep -q 'refusing to run' "$tmp/err"; then
    echo "ok    local-podman.sh run without ENVMGR_TEST_PACKAGES"
  else
    echo "FAIL  local-podman.sh run without ENVMGR_TEST_PACKAGES:"; sed 's/^/      /' "$tmp/err"; fails=$((fails + 1))
  fi
else
  echo "skip  local-podman.sh (no podman here)"
fi

# The guard comes first: run-job.sh sources lib.sh and calls ci_guard before
# any other command of its own.
cases=$((cases + 1))
first=
while IFS= read -r line; do
  case "$line" in
    "" | "#"* | "set "* | "here="* | ". \"\$here/lib.sh\"") continue ;;
  esac
  first=$line
  break
done <"$here/run-job.sh"
if [ "$first" = ci_guard ]; then
  echo "ok    run-job.sh calls ci_guard before anything else"
else
  echo "FAIL  run-job.sh: first command is '$first', not ci_guard"; fails=$((fails + 1))
fi

echo "$cases cases, $fails failed"
[ "$fails" = 0 ]
