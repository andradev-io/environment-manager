// Package hook generates the shell init code that makes a shell follow the
// machine-wide profile selection (internal/selected), and installs it in the
// shell's profile file.
//
// On every prompt (zsh and fish also before every command line) the hook does a
// cheap in-shell check of selected.json and of the active profile's file
// (PowerShell: last-write time and size; bash/zsh/fish: the file content, read
// with a builtin) against the values cached in the session, and only when one
// changed runs `envmgr sync` and evaluates its output. Pinned sessions
// (ENVMGR_PINNED) do not check selected.json. Nothing is printed when nothing
// changes; the previous exit status is preserved for the user's prompt.
package hook

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/andradev-io/environment-manager/internal/selected"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// ErrCmdUnsupported is returned for cmd, which has no prompt hook.
var ErrCmdUnsupported = errors.New(`cmd has no prompt hook, so it cannot follow the selection automatically; ` +
	`apply it by hand with: envmgr follow --shell cmd > "%TEMP%\envmgr.cmd" && "%TEMP%\envmgr.cmd" (or use PowerShell)`)

// Params are the values embedded in the hook script.
type Params struct {
	// Exe is the absolute path of the envmgr binary the hook calls.
	Exe string
	// DefaultSelection is the selected.json path used when ENVMGR_HOME is not
	// set in the shell at prompt time.
	DefaultSelection string
	// GOOS selects path style (forward slashes for POSIX shells on Windows);
	// empty means runtime.GOOS.
	GOOS string
}

// DefaultSelectionPath returns selected.json under the default home that
// applies when ENVMGR_HOME is unset (<user config dir>/envmgr).
func DefaultSelectionPath(userConfigDir string) string {
	return filepath.Join(userConfigDir, "envmgr", selected.FileName)
}

func (p Params) posixPath(s string) string {
	goos := p.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "windows" {
		return strings.ReplaceAll(s, `\`, "/")
	}
	return s
}

// Script returns the init code for shell k.
func Script(k shell.Kind, p Params) (string, error) {
	if p.Exe == "" || p.DefaultSelection == "" {
		return "", errors.New("hook: missing executable or selection path")
	}
	for _, s := range []string{p.Exe, p.DefaultSelection} {
		if strings.ContainsAny(s, "\x00\r\n") {
			return "", fmt.Errorf("hook: path %q contains a control character", s)
		}
	}
	switch k {
	case shell.Bash:
		return bashScript(p), nil
	case shell.Zsh:
		return zshScript(p), nil
	case shell.Fish:
		return fishScript(p), nil
	case shell.PowerShell:
		return powershellScript(p), nil
	case shell.Cmd:
		return "", ErrCmdUnsupported
	}
	return "", fmt.Errorf("unsupported shell %q", k)
}

// posixBody is the hook function body shared by bash and zsh.
func posixBody(k shell.Kind) string {
	return `__envmgr_hook() {
  local __envmgr_ret=$?
  local __envmgr_f __envmgr_cur __envmgr_sync=""
  if [ -z "${ENVMGR_PINNED:-}" ] || [ "${ENVMGR_PINNED}" = 0 ]; then
    __envmgr_f="${ENVMGR_HOME:+$ENVMGR_HOME/selected.json}"
    __envmgr_f="${__envmgr_f:-$__envmgr_default_sel}"
    __envmgr_cur=""
    if [ -f "$__envmgr_f" ]; then
      { IFS= read -r -d '' __envmgr_cur < "$__envmgr_f"; } 2>/dev/null || true
    fi
    __envmgr_cur="$__envmgr_f|$__envmgr_cur"
    if [ "$__envmgr_cur" != "${__envmgr_last-}" ]; then
      __envmgr_last=$__envmgr_cur
      __envmgr_sync=1
    fi
  fi
  if [ -n "${ENVMGR_PROFILE:-}" ]; then
    __envmgr_f="${ENVMGR_HOME:-${__envmgr_default_sel%/*}}/profiles/$ENVMGR_PROFILE.json"
    __envmgr_cur=""
    if [ -f "$__envmgr_f" ]; then
      { IFS= read -r -d '' __envmgr_cur < "$__envmgr_f"; } 2>/dev/null || true
    fi
    __envmgr_cur="$__envmgr_f|$__envmgr_cur"
    if [ "$__envmgr_cur" != "${__envmgr_last_profile-}" ]; then
      __envmgr_last_profile=$__envmgr_cur
      __envmgr_sync=1
    fi
  fi
  if [ -n "$__envmgr_sync" ]; then
    eval "$("$__envmgr_exe" sync --shell ` + string(k) + `)"
  fi
  return $__envmgr_ret
}
`
}

func bashScript(p Params) string {
	return `# envmgr hook (bash): follow the machine-wide profile selection (envmgr select / tray).
__envmgr_exe=` + shell.BashQuote(p.posixPath(p.Exe)) + `
__envmgr_default_sel=` + shell.BashQuote(p.posixPath(p.DefaultSelection)) + `
` + posixBody(shell.Bash) + `case ";${PROMPT_COMMAND[*]:-};" in
  *__envmgr_hook*) ;;
  *)
    if [[ "$(declare -p PROMPT_COMMAND 2>/dev/null)" == "declare -a"* ]]; then
      PROMPT_COMMAND=(__envmgr_hook "${PROMPT_COMMAND[@]}")
    else
      PROMPT_COMMAND="__envmgr_hook${PROMPT_COMMAND:+;$PROMPT_COMMAND}"
    fi
    ;;
esac
# bash has no preexec of its own; with bash-preexec loaded, also check before each command.
if [ -n "${bash_preexec_imported:-${__bp_imported:-}}" ]; then
  case " ${preexec_functions[*]:-} " in
    *" __envmgr_hook "*) ;;
    *) preexec_functions+=(__envmgr_hook) ;;
  esac
fi
`
}

func zshScript(p Params) string {
	return `# envmgr hook (zsh): follow the machine-wide profile selection (envmgr select / tray).
__envmgr_exe=` + shell.BashQuote(p.posixPath(p.Exe)) + `
__envmgr_default_sel=` + shell.BashQuote(p.posixPath(p.DefaultSelection)) + `
` + posixBody(shell.Zsh) + `autoload -Uz add-zsh-hook
add-zsh-hook precmd __envmgr_hook
# Also before each command line, so it already sees a change made meanwhile.
add-zsh-hook preexec __envmgr_hook
`
}

func fishScript(p Params) string {
	return `# envmgr hook (fish): follow the machine-wide profile selection (envmgr select / tray).
set -g __envmgr_exe ` + shell.FishQuote(p.posixPath(p.Exe)) + `
set -g __envmgr_default_sel ` + shell.FishQuote(p.posixPath(p.DefaultSelection)) + `
function __envmgr_hook --on-event fish_prompt
    set -l do_sync 0
    if not set -q ENVMGR_PINNED; or test -z "$ENVMGR_PINNED"; or test "$ENVMGR_PINNED" = 0
        set -l f $__envmgr_default_sel
        if set -q ENVMGR_HOME; and test -n "$ENVMGR_HOME"
            set f "$ENVMGR_HOME/selected.json"
        end
        set -l cur ""
        if test -f "$f"
            read -z cur < "$f" 2>/dev/null
        end
        set cur "$f|$cur"
        if not set -q __envmgr_last; or test "$cur" != "$__envmgr_last"
            set -g __envmgr_last $cur
            set do_sync 1
        end
    end
    if set -q ENVMGR_PROFILE; and test -n "$ENVMGR_PROFILE"
        set -l dir (string replace -r '/[^/]*$' '' -- $__envmgr_default_sel)
        if set -q ENVMGR_HOME; and test -n "$ENVMGR_HOME"
            set dir $ENVMGR_HOME
        end
        set -l f "$dir/profiles/$ENVMGR_PROFILE.json"
        set -l cur ""
        if test -f "$f"
            read -z cur < "$f" 2>/dev/null
        end
        set cur "$f|$cur"
        if not set -q __envmgr_last_profile; or test "$cur" != "$__envmgr_last_profile"
            set -g __envmgr_last_profile $cur
            set do_sync 1
        end
    end
    if test $do_sync = 1
        $__envmgr_exe sync --shell fish | source
    end
end
# Also before each command line, so it already sees a change made meanwhile.
function __envmgr_preexec --on-event fish_preexec
    __envmgr_hook
end
`
}

// powershellScript is pure ASCII (paths go through PowerShellQuote) because
// Windows PowerShell decodes native output with the OEM code page. It must be
// evaluated as a whole: envmgr hook powershell | Out-String | Invoke-Expression.
func powershellScript(p Params) string {
	return `# envmgr hook (PowerShell): follow the machine-wide profile selection (envmgr select / tray).
$global:__envmgr_exe = ` + shell.PowerShellQuote(p.Exe) + `
$global:__envmgr_default_sel = ` + shell.PowerShellQuote(p.DefaultSelection) + `
if (-not (Test-Path Variable:global:__envmgr_last)) { $global:__envmgr_last = $null }
if (-not (Test-Path Variable:global:__envmgr_last_profile)) { $global:__envmgr_last_profile = $null }
function global:__envmgr_key($f) {
    try {
        $i = [System.IO.FileInfo]::new($f)
        if ($i.Exists) { return $f + '|' + $i.LastWriteTimeUtc.Ticks + '|' + $i.Length }
    } catch { }
    return $f + '|missing'
}
function global:__envmgr_hook {
    $sync = $false
    if (-not $env:ENVMGR_PINNED -or $env:ENVMGR_PINNED -eq '0') {
        $f = $global:__envmgr_default_sel
        if ($env:ENVMGR_HOME) { $f = [System.IO.Path]::Combine($env:ENVMGR_HOME, 'selected.json') }
        $key = __envmgr_key $f
        if ($key -ne $global:__envmgr_last) { $global:__envmgr_last = $key; $sync = $true }
    }
    if ($env:ENVMGR_PROFILE) {
        $dir = $env:ENVMGR_HOME
        if (-not $dir) { $dir = [System.IO.Path]::GetDirectoryName($global:__envmgr_default_sel) }
        $key = __envmgr_key ($dir + [System.IO.Path]::DirectorySeparatorChar + 'profiles' + [System.IO.Path]::DirectorySeparatorChar + $env:ENVMGR_PROFILE + '.json')
        if ($key -ne $global:__envmgr_last_profile) { $global:__envmgr_last_profile = $key; $sync = $true }
    }
    if ($sync) {
        $code = & $global:__envmgr_exe sync --shell powershell
        foreach ($line in @($code)) { if ($line) { Invoke-Expression $line } }
    }
}
$__envmgr_prev = Get-Command prompt -CommandType Function -ErrorAction SilentlyContinue
if (-not $__envmgr_prev -or $__envmgr_prev.ScriptBlock.ToString() -notmatch '__envmgr_hook') {
    if ($__envmgr_prev) {
        $global:__envmgr_orig_prompt = $__envmgr_prev.ScriptBlock
    } else {
        $global:__envmgr_orig_prompt = { "PS $($executionContext.SessionState.Path.CurrentLocation)$('>' * ($nestedPromptLevel + 1)) " }
    }
    function global:prompt {
        $__envmgr_ok = $?
        $__envmgr_lec = $global:LASTEXITCODE
        try { __envmgr_hook } catch { Write-Host "envmgr hook: $_" -ForegroundColor Red }
        $global:LASTEXITCODE = $__envmgr_lec
        if (-not $__envmgr_ok) { Write-Error '' -ErrorAction Ignore }
        & $global:__envmgr_orig_prompt
    }
}
Remove-Variable __envmgr_prev -ErrorAction SilentlyContinue
`
}
