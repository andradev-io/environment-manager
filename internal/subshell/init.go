package subshell

import (
	"fmt"
	"strings"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// launch is how a shell is started: its arguments (dir is the temporary
// folder, with forward slashes) and the startup files to write there.
type launch struct {
	args  func(dir string) []string
	files map[string]string
}

// launchFor returns the launch of shell k. names are the variables the init
// code sets again; they are checked once more, since they become shell code.
func launchFor(k shell.Kind, names []string, goos string) (launch, error) {
	for _, n := range names {
		if !profile.ValidVar(n) {
			return launch{}, fmt.Errorf("invalid variable name %q", n)
		}
	}
	fixed := func(args ...string) func(string) []string {
		return func(string) []string { return args }
	}
	switch k {
	case shell.Bash:
		return launch{
			args:  func(dir string) []string { return []string{"--rcfile", dir + "/bashrc", "-i"} },
			files: map[string]string{"bashrc": bashrc(names, goos)},
		}, nil
	case shell.Zsh:
		return launch{
			args:  fixed("-i"),
			files: map[string]string{".zshenv": zshenv(names, goos), ".zshrc": zshrc},
		}, nil
	case shell.Fish:
		return launch{args: fixed("-i", "-C", fishInit(names))}, nil
	case shell.PowerShell:
		return launch{args: fixed("-NoLogo", "-NoExit", "-Command", powershellInit(names))}, nil
	case shell.Cmd:
		return launch{args: fixed("/K")}, nil
	}
	return launch{}, fmt.Errorf("unsupported shell %q", k)
}

const fileHeader = `# Written by "envmgr shell" and removed once the shell has started. It holds
# variable names, never values.
`

// The init code is a function defined before the user's files are read, so
// their aliases cannot change it; "builtin" and "command" keep their functions
// out of it. Every step tolerates set -e, set -u and read-only variables.
//
// For each NAME it sets NAME to its shadow's value again, and the backup
// ENVMGR_PREV_<NAME> to the value NAME had before the profile (none when it had
// none). Whatever the startup files made of NAME is dropped, so "deactivate"
// leaves nothing of the profile behind, even when a startup file built on the
// profile's value (PATH="/x:$PATH"). ENVMGR_* state has no backup.

// bashAdopt and zshAdopt are for bash and zsh on Windows only. Their runtime rewrites
// some variables on start (PATH=C:\x becomes /c/x) and changes the case of
// some names (Path becomes PATH): the shadow takes the rewritten value, and a
// name that is gone is left alone. The value from before the profile is not
// rewritten by the runtime, so cygpath does it. %s: the names.
const bashAdopt = `for __envmgr_n in %s; do
  if [[ -z "${!__envmgr_n+x}" ]]; then
    \builtin unset "ENVMGR_SHELL_SET_$__envmgr_n" "ENVMGR_SHELL_PREV_$__envmgr_n"
    continue
  fi
  case $__envmgr_n in
    PATH|HOME|TMP|TEMP|TMPDIR|LD_LIBRARY_PATH)
      \builtin export "ENVMGR_SHELL_SET_$__envmgr_n=${!__envmgr_n}"
      __envmgr_b=ENVMGR_SHELL_PREV_$__envmgr_n
      __envmgr_o=-u
      case $__envmgr_n in
        *PATH) __envmgr_o=-up ;;
      esac
      if [[ -x /usr/bin/cygpath && -n "${!__envmgr_b-}" ]]; then
        __envmgr_v=$(\command /usr/bin/cygpath $__envmgr_o "${!__envmgr_b}") && \builtin export "$__envmgr_b=$__envmgr_v"
      fi
      ;;
  esac
done
\builtin unset __envmgr_n __envmgr_b __envmgr_o __envmgr_v
`

func bashrc(names []string, goos string) string {
	list := strings.Join(names, " ")
	adopt := ""
	if goos == "windows" {
		adopt = fmt.Sprintf(bashAdopt, list)
	}
	return fileHeader + `__envmgr_shell_init() {
  \builtin local __envmgr_n __envmgr_s __envmgr_p __envmgr_b
  for __envmgr_n in ` + list + `; do
    __envmgr_s=ENVMGR_SHELL_SET_$__envmgr_n
    __envmgr_p=ENVMGR_PREV_$__envmgr_n
    __envmgr_b=ENVMGR_SHELL_PREV_$__envmgr_n
    if [[ -n "${!__envmgr_s+x}" ]]; then
      if [[ $__envmgr_n != ENVMGR_* ]]; then
        if [[ -n "${!__envmgr_b+x}" ]]; then
          \builtin export "$__envmgr_p=${!__envmgr_b}" || :
          \builtin unset "$__envmgr_b" || :
        else
          \builtin unset "$__envmgr_p" || :
        fi
      fi
      \builtin export "$__envmgr_n=${!__envmgr_s}" || :
      \builtin unset "$__envmgr_s" || :
    fi
  done
  \command rm -f -- "${BASH_SOURCE[0]}" 2>/dev/null || :
  \command rmdir -- "${BASH_SOURCE[0]%/*}" 2>/dev/null || :
}
` + adopt + `if [[ -r ~/.bashrc ]]; then \builtin . ~/.bashrc || :; fi
__envmgr_shell_init || :
\builtin unset -f __envmgr_shell_init
`
}

const zshAdopt = `for __envmgr_n in %s; do
  if (( ! ${(P)+__envmgr_n} )); then
    builtin unset "ENVMGR_SHELL_SET_$__envmgr_n" "ENVMGR_SHELL_PREV_$__envmgr_n"
    continue
  fi
  case $__envmgr_n in
    (PATH|HOME|TMP|TEMP|TMPDIR|LD_LIBRARY_PATH)
      builtin export "ENVMGR_SHELL_SET_$__envmgr_n=${(P)__envmgr_n}"
      __envmgr_b=ENVMGR_SHELL_PREV_$__envmgr_n
      __envmgr_o=-u
      case $__envmgr_n in
        (*PATH) __envmgr_o=-up ;;
      esac
      if [[ -x /usr/bin/cygpath && -n "${(P)__envmgr_b-}" ]]; then
        __envmgr_v=$(command /usr/bin/cygpath $__envmgr_o "${(P)__envmgr_b}") && builtin export "$__envmgr_b=$__envmgr_v"
      fi
      ;;
  esac
done
builtin unset __envmgr_n __envmgr_b __envmgr_o __envmgr_v
`

// zshenv is <tmp>/.zshenv. zsh reads it because ZDOTDIR is the temporary
// folder; it reads the user's own .zshenv with the user's ZDOTDIR (which that
// file may change), then points ZDOTDIR back for <tmp>/.zshrc.
func zshenv(names []string, goos string) string {
	list := strings.Join(names, " ")
	adopt := ""
	if goos == "windows" {
		adopt = fmt.Sprintf(zshAdopt, list)
	}
	return fileHeader + `__envmgr_shell_init() {
  emulate -L zsh
  setopt no_err_exit no_err_return no_xtrace unset
  builtin local __envmgr_n __envmgr_s __envmgr_p __envmgr_b
  for __envmgr_n in ` + list + `; do
    __envmgr_s=ENVMGR_SHELL_SET_$__envmgr_n
    __envmgr_p=ENVMGR_PREV_$__envmgr_n
    __envmgr_b=ENVMGR_SHELL_PREV_$__envmgr_n
    if (( ${(P)+__envmgr_s} )); then
      {
        if [[ $__envmgr_n != ENVMGR_* ]]; then
          if (( ${(P)+__envmgr_b} )); then
            builtin export "$__envmgr_p=${(P)__envmgr_b}"
            builtin unset "$__envmgr_b"
          else
            builtin unset "$__envmgr_p"
          fi
        fi
        builtin export "$__envmgr_n=${(P)__envmgr_s}"
      } always {
        TRY_BLOCK_ERROR=0
      }
      builtin unset "$__envmgr_s"
    fi
  done
  command rm -rf -- "$__envmgr_shell_dir" 2>/dev/null
  builtin unset __envmgr_shell_dir __envmgr_shell_user
  return 0
}
# /etc/zshrc may have put files next to the temporary startup files: the
# history (macOS) and Terminal.app's sessions go where the user has them.
__envmgr_shell_paths() {
  emulate -L zsh
  setopt no_err_exit no_err_return no_xtrace unset
  builtin local __envmgr_n
  for __envmgr_n in HISTFILE ${(k)parameters[(I)SHELL_SESSION_*]}; do
    if [[ "${(P)__envmgr_n}" == "$__envmgr_shell_dir"/* ]]; then
      : ${(P)__envmgr_n::="${ZDOTDIR:-$HOME}${${(P)__envmgr_n}#"$__envmgr_shell_dir"}"}
    fi
  done
  return 0
}
` + adopt + `__envmgr_shell_dir=$ZDOTDIR
if (( ${+ENVMGR_SHELL_ZDOTDIR} )); then
  ZDOTDIR=$ENVMGR_SHELL_ZDOTDIR
  builtin unset ENVMGR_SHELL_ZDOTDIR
else
  builtin unset ZDOTDIR
fi
if [[ -r "${ZDOTDIR-$HOME}/.zshenv" ]]; then
  { builtin source "${ZDOTDIR-$HOME}/.zshenv" || : } always { TRY_BLOCK_ERROR=0 }
fi
if (( ${+ZDOTDIR} )); then __envmgr_shell_user=$ZDOTDIR; fi
if [[ -o rcs ]]; then
  ZDOTDIR=$__envmgr_shell_dir
else
  # The user's .zshenv turned the other startup files off.
  __envmgr_shell_init
  builtin unset -f __envmgr_shell_init __envmgr_shell_paths
fi
`
}

// zshrc is <tmp>/.zshrc; its functions come from <tmp>/.zshenv.
const zshrc = fileHeader + `if (( ${+__envmgr_shell_user} )); then ZDOTDIR=$__envmgr_shell_user; else builtin unset ZDOTDIR; fi
__envmgr_shell_paths
if [[ -r "${ZDOTDIR-$HOME}/.zshrc" ]]; then
  { builtin source "${ZDOTDIR-$HOME}/.zshrc" || : } always { TRY_BLOCK_ERROR=0 }
fi
__envmgr_shell_init
builtin unset -f __envmgr_shell_init __envmgr_shell_paths
`

// fishInit runs after config.fish (fish -C).
func fishInit(names []string) string {
	return `function __envmgr_shell_init
    for __envmgr_n in ` + strings.Join(names, " ") + `
        set -l __envmgr_s ENVMGR_SHELL_SET_$__envmgr_n
        set -l __envmgr_p ENVMGR_PREV_$__envmgr_n
        if set -q $__envmgr_s
            if not string match -q -- 'ENVMGR_*' $__envmgr_n
                set -l __envmgr_b ENVMGR_SHELL_PREV_$__envmgr_n
                if set -q $__envmgr_b
                    set -gx $__envmgr_p $$__envmgr_b
                    set -e $__envmgr_b
                else
                    set -e $__envmgr_p
                end
            end
            set -gx $__envmgr_n $$__envmgr_s
            set -e $__envmgr_s
        end
    end
end
__envmgr_shell_init
functions -e __envmgr_shell_init
`
}

// powershellInit runs after the profile files (-NoExit -Command). It uses .NET
// calls only: cmdlets could be aliased, or missing when Windows PowerShell
// inherits pwsh's module path. It holds no double quote, which powershell.exe's
// command line would need escaped, and [NullString] because $null would reach
// .NET as an empty string.
func powershellInit(names []string) string {
	return `& { foreach ($n in @('` + strings.Join(names, "','") + `')) { ` +
		`$s = [Environment]::GetEnvironmentVariable('ENVMGR_SHELL_SET_' + $n); ` +
		`if ($null -ne $s) { ` +
		`if ($n -notlike 'ENVMGR_*') { ` +
		`$b = [Environment]::GetEnvironmentVariable('ENVMGR_SHELL_PREV_' + $n); ` +
		`if ($null -eq $b) { [Environment]::SetEnvironmentVariable('ENVMGR_PREV_' + $n, [NullString]::Value) } ` +
		`else { [Environment]::SetEnvironmentVariable('ENVMGR_PREV_' + $n, $b); ` +
		`[Environment]::SetEnvironmentVariable('ENVMGR_SHELL_PREV_' + $n, [NullString]::Value) } }; ` +
		`[Environment]::SetEnvironmentVariable($n, $s); ` +
		`[Environment]::SetEnvironmentVariable('ENVMGR_SHELL_SET_' + $n, [NullString]::Value) } } }`
}
