# shellcheck shell=bash
# Shared by the tests of the shells envmgr does not support (nu, elvish, xonsh,
# tcsh, csh, dash, ksh93, mksh, ash, yash, posh, rc). Source it after lib.sh:
#
#   . "$(dirname "${BASH_SOURCE[0]}")/../others-common.sh"
#
# The checks pin what envmgr does today. A check whose name starts with
# "finding:" passes while a known weakness is still there.
#
# Without --shell, envmgr refuses to print code for a shell that cannot run any
# of it (ot_cannot_eval) and keeps the bash code for the POSIX ones.

OT_URL=http://dev.example.test:3000
OT_SUPPORTED='\(supported: bash, zsh, fish, powershell, pwsh, cmd\)'

# ot_check NAME WANT GOT
ot_check() {
  if [ "$2" = "$3" ]; then pass "$1"; else fail "$1" "want '$2', got '$3'"; fi
}

# ot_wait NAME ERE: wait for a screen line.
ot_wait() {
  if sh_wait "$2"; then pass "$1"; else fail "$1" "no line matches: $2"; fi
}

# ot_run SHELL: "envmgr run <profile> -- <shell>" typed in bash: values arrive
# exact, the shell's exit status comes back, bash is not changed.
ot_run() {
  local cmd
  cmd=$(lab_shell_cmd "$1")
  sh_start_shell bash || { fail "run: parent bash starts"; return 1; }
  sh_send "envmgr run tricky -- $cmd; echo \"st=\$?=\""
  if sh_ready; then
    check_env "run: interactive shell has the variable" MY_API_URL http://tricky.example.test
    check_env "run: quotes, \$, ; and non-ASCII are exact" GREETING "$LAB_TRICKY"
    sh_send 'exit 3'
    ot_wait "run: exit status of the shell comes back" 'st=3='
    check_unset "run: parent unchanged (variable)" MY_API_URL
    check_unset "run: parent unchanged (greeting)" GREETING
  else
    fail "run: interactive shell starts" "no answer"
  fi
  sh_stop
}

# ot_startup NAME WANT CMD...: MY_API_URL seen in "envmgr run dev -- CMD" while
# the shell's startup file (written by the caller) sets it to "from-startup".
ot_startup() {
  local name=$1 want=$2
  shift 2
  if sh_start envmgr run dev -- "$@" && sh_ready 30; then
    check_env "$name" MY_API_URL "$want"
  else
    fail "$name" "no answer from the shell"
  fi
  sh_stop
}

# ot_refusal NAME ARGS...: the command exits 1 with empty stdout; its stderr is
# left in ot_last_err.
ot_refusal() {
  local name=$1 out code err="$LAB_TMP/refusal.err"
  shift
  out=$("$@" 2>"$err" </dev/null)
  code=$?
  if [ "$code" = 1 ] && [ -z "$out" ]; then
    pass "$name: exit 1, nothing on stdout"
  else
    fail "$name: exit 1, nothing on stdout" "exit $code, stdout '$out'"
  fi
  ot_last_err=$(cat "$err")
}

# ot_shell_refused SHELL PATH NAME...: "envmgr shell" and "use" refuse this
# shell, called from a script and typed inside the shell itself.
ot_shell_refused() {
  local shell=$1 path=$2 n msg
  shift 2
  for n in "$@"; do
    msg="unsupported shell \"$n\" (supported: bash, zsh, fish, powershell, pwsh, cmd)"
    ot_refusal "shell --shell $n" envmgr shell dev --shell "$n"
    ot_check "shell --shell $n: message suggests 'run'" "$msg; or run it with the profile: envmgr run dev -- $n" "$ot_last_err"
    ot_refusal "use --shell $n" envmgr use dev --shell "$n"
    ot_check "use --shell $n: message" "$msg" "$ot_last_err"
  done
  ot_refusal "shell with SHELL=$path" env "SHELL=$path" envmgr shell dev
  ot_check "shell with SHELL=$path: message suggests --shell and 'run'" \
    "your shell (SHELL=\"$path\") is not bash, zsh or fish; choose one with --shell; or run it with the profile: envmgr run dev -- ${path##*/}" "$ot_last_err"

  sh_start_shell "$shell" || { fail "inside: $shell starts"; return 1; }
  sh_send "envmgr shell dev --shell $1"
  ot_wait "inside: --shell $1 is refused clearly" "unsupported shell \"$1\" $OT_SUPPORTED"
  sh_send "env SHELL=$path envmgr shell dev"
  ot_wait "inside: SHELL=$path is refused clearly" "your shell \\(SHELL=\"$path\"\\) is not bash, zsh or fish; choose one with --shell"
  check_unset "inside: nothing half-started (profile)" ENVMGR_PROFILE
  check_unset "inside: nothing half-started (variable)" MY_API_URL
  if sh_capture | grep -q 'shell with profile' || compgen -G "${TMPDIR:-/tmp}/envmgr-shell-*" >/dev/null; then
    fail "inside: nothing half-started (no shell, no temporary folder)"
  else
    pass "inside: nothing half-started (no shell, no temporary folder)"
  fi
  sh_stop
}

# ot_shell_fallback SHELL: from inside the shell, with a login shell of bash
# (the lab's SHELL), "envmgr shell" starts bash; so does the suggested --shell.
ot_shell_fallback() {
  local args
  sh_start_shell "$1" || { fail "inside: $1 starts"; return 1; }
  for args in '' ' --shell bash'; do
    _lab_tmux clear-history -t "$LAB_SESSION:"
    sh_send "envmgr shell dev$args"
    ot_wait "inside: 'envmgr shell dev$args' names the shell it starts" 'envmgr: shell with profile "dev" \(3 variables\): starting bash; "exit" returns'
    sh_ready || { fail "inside: child of 'envmgr shell dev$args' answers"; return 1; }
    sh_send 'echo "bv=${BASH_VERSION:+bash}="'
    ot_wait "inside: 'envmgr shell dev$args' starts bash, not $1" 'bv=bash='
    check_env "inside: 'envmgr shell dev$args' sets the variable" MY_API_URL "$OT_URL"
    sh_send 'exit'
    sleep 1
    check_unset "inside: $1 unchanged after exit$args" MY_API_URL
  done
  sh_stop
}

# ot_cannot_eval SHELL PATH: without --shell, a shell that can run none of the
# code gets exit 1, nothing on stdout and the 'run' command to use instead.
ot_cannot_eval() {
  local name=${2##*/}
  ot_refusal "use with SHELL=$2" env "SHELL=$2" envmgr use dev
  ot_check "use with SHELL=$2: message suggests 'run'" \
    "your shell (SHELL=\"$2\") cannot run envmgr's activation code (bash, zsh, fish, powershell and cmd only); start it with the profile instead: envmgr run dev -- $name (or choose a syntax with --shell)" "$ot_last_err"
  ot_refusal "deactivate with SHELL=$2" env "SHELL=$2" envmgr deactivate
}

# ot_bash_fallback SHELL PATH: without --shell, a POSIX shell gets bash code.
ot_bash_fallback() {
  local out err="$LAB_TMP/auto.err"
  local name="'use' with SHELL=$2 prints bash code"
  out=$(SHELL=$2 envmgr use dev 2>"$err" </dev/null)
  if [[ $out == *"export MY_API_URL='$OT_URL'"* ]] &&
    [ "$(cat "$err")" = 'envmgr: activated profile "dev" (3 variables)' ]; then
    pass "$name"
  else
    fail "$name" "$out $(cat "$err")"
  fi
}

# ot_posix_eval SHELL: the bash/zsh/sh code of use and deactivate, evaluated in
# a POSIX shell.
ot_posix_eval() {
  local -a cmd
  read -ra cmd <<<"$(lab_shell_cmd "$1")"
  envmgr set multi MULTI $'one\ntwo  three' 2>/dev/null || fail "eval: multi-line profile"
  sh_start env MY_API_URL=orig "SHELL=/usr/bin/$1" "${cmd[@]}" && sh_ready ||
    { fail "eval: $1 starts"; return 1; }
  sh_send 'eval "$(envmgr use dev --shell bash)"'
  check_env "eval: use --shell bash sets the variable" MY_API_URL "$OT_URL"
  check_env "eval: session pinned" ENVMGR_PINNED 1
  sh_send 'eval "$(envmgr use tricky --shell sh)"'
  check_env "eval: use --shell sh, tricky value exact" GREETING "$LAB_TRICKY"
  check_unset "eval: variable of the previous profile gone" API_KEY
  sh_send 'eval "$(envmgr use multi)"'
  check_env "eval: use without --shell, newline and spaces exact" MULTI 'one\ntwo  three'
  check_env "eval: switching restores the original value" MY_API_URL orig
  sh_send 'set -eu'
  sh_send 'eval "$(envmgr use dev --shell zsh)"'
  check_env "eval: use --shell zsh under set -eu" MY_API_URL "$OT_URL"
  sh_send 'eval "$(envmgr deactivate --shell bash)"'
  check_env "eval: deactivate restores the original value" MY_API_URL orig
  check_unset "eval: deactivate removes the profile name" ENVMGR_PROFILE
  check_unset "eval: deactivate removes a profile variable" API_KEY
  check_unset "eval: deactivate removes the backup" ENVMGR_PREV_MY_API_URL
  check_unset "eval: deactivate removes ENVMGR_VARS" ENVMGR_VARS
  sh_stop
}

# ot_posix SHELL: everything but the startup files, for the POSIX family.
ot_posix() {
  ot_run "$1"
  ot_posix_eval "$1"
  ot_shell_refused "$1" "/usr/bin/$1" "$1"
  ot_shell_fallback "$1"
  ot_bash_fallback "$1" "/usr/bin/$1"
}

# ot_env_file WANT CMD...: an interactive shell with $ENV naming a file that
# sets the variable.
ot_env_file() {
  local want=$1
  shift
  echo 'export MY_API_URL=from-startup' >"$HOME/env.sh"
  export ENV="$HOME/env.sh"
  ot_startup "startup: \$ENV file, 'run' value is '$want'" "$want" "$@"
  unset ENV
}

# ot_login_profile FILE WANT CMD...: a login shell (-l) reading FILE. FILE also
# restores PATH, which /etc/profile resets. FILE is left empty afterwards.
ot_login_profile() {
  local file=$1 want=$2
  shift 2
  printf 'export PATH=/opt/lab/bin:$PATH\nexport MY_API_URL=from-startup\n' >"$HOME/$file"
  ot_startup "startup: login ~/$file, 'run' value is '$want'" "$want" "$@" -l
  : >"$HOME/$file"
}
