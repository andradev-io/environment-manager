package promptcmd

import (
	"fmt"
	"strings"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// nameChars are the only characters a name may show in a prompt. They are
// listed one by one because a range such as A-Z depends on the shell's locale,
// and none of them means anything to a prompt, a pattern or an expansion.
const nameChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-"

// snippet returns the prompt code for shell k. home is the envmgr home used
// when ENVMGR_HOME is not set at prompt time; goos selects the path style. An
// empty home (zsh and fish only) means the default home, found when the code is
// loaded.
func snippet(k shell.Kind, home, goos string) (string, error) {
	if strings.ContainsAny(home, "\x00\r\n") {
		return "", fmt.Errorf("envmgr home %q contains a control character", home)
	}
	var text string
	switch k {
	case shell.Bash:
		text, home = bashSnippet, shell.BashQuote(posixPath(home, goos))
	case shell.Zsh:
		return ZshFill(zshSnippet, home, goos)
	case shell.Fish:
		return FishFill(fishSnippet, home, goos)
	case shell.PowerShell:
		text, home = powershellSnippet, shell.PowerShellQuote(home)
	default:
		return "", fmt.Errorf("no prompt snippet for %s (supported: zsh, bash, fish, powershell)", k)
	}
	return render(text, home, ""), nil
}

// ZshFill fills the placeholders of a zsh or bash integration file: @SETHOME@
// (a whole line), @READ@ and the names they use. home and goos are as in
// snippet.
func ZshFill(text, home, goos string) (string, error) {
	if strings.ContainsAny(home, "\x00\r\n") {
		return "", fmt.Errorf("envmgr home %q contains a control character", home)
	}
	set := zshDefaultHome
	if home != "" {
		set = "__envmgr_prompt_home=" + shell.BashQuote(posixPath(home, goos))
	}
	return render(text, "", set), nil
}

// FishFill is ZshFill for fish; @FISHCORE@ is the code that reads the names.
func FishFill(text, home, goos string) (string, error) {
	if strings.ContainsAny(home, "\x00\r\n") {
		return "", fmt.Errorf("envmgr home %q contains a control character", home)
	}
	set := fishDefaultHome
	if home != "" {
		set = "set -g __envmgr_prompt_home " + shell.FishQuote(posixPath(home, goos))
	}
	return render(text, "", set), nil
}

// The default home as profile.DefaultDir finds it, without starting a program.
const zshDefaultHome = `case "$OSTYPE" in
  darwin*) __envmgr_prompt_home="$HOME/Library/Application Support/envmgr" ;;
  msys*|cygwin*) __envmgr_prompt_home="${APPDATA-}/envmgr" ;;
  *) __envmgr_prompt_home="${XDG_CONFIG_HOME:-$HOME/.config}/envmgr" ;;
esac`

const fishDefaultHome = `if test -d /System/Library
    set -g __envmgr_prompt_home "$HOME/Library/Application Support/envmgr"
else if test "$OS" = Windows_NT
    set -g __envmgr_prompt_home "$APPDATA/envmgr"
else if test -n "$XDG_CONFIG_HOME"
    set -g __envmgr_prompt_home "$XDG_CONFIG_HOME/envmgr"
else
    set -g __envmgr_prompt_home "$HOME/.config/envmgr"
end`

func posixPath(path, goos string) string {
	if goos == "windows" {
		return strings.ReplaceAll(path, `\`, "/")
	}
	return path
}

// render fills the placeholders of a snippet; home is already quoted and
// setHome is the line, or lines, of a zsh or fish file that sets the home.
func render(text, home, setHome string) string {
	text = strings.NewReplacer("@READ@", posixRead, "@TEXT@", zshText, "@FISHCORE@", fishCore).Replace(text)
	// One pass, so nothing inside the home path is replaced again.
	return strings.NewReplacer(
		"@HOME@", home,
		"@SETHOME@", setHome,
		"@CHARS@", nameChars,
		"@FILE@", configsrc.CurrentServerFile,
		"@SERVER@", configsrc.EnvServerName,
		"@URL@", configsrc.EnvServer,
	).Replace(text)
}

// posixRead sets profile, server and access with builtins only.
const posixRead = `  local file profile="${ENVMGR_PROFILE:-}" server="${@SERVER@:-}" access="" rest=""
  if [ -z "$server" ] && [ -n "${@URL@:-}" ]; then
    server=env-url
  elif [ -z "$server" ]; then
    file="${ENVMGR_HOME:-$__envmgr_prompt_home}/@FILE@"
    if [ -f "$file" ]; then
      { IFS=$' \t\r\n' read -r server access rest < "$file"; } 2>/dev/null || true
    fi
  fi
  profile="${profile//[!@CHARS@]/}"
  server="${server//[!@CHARS@]/}"
`

// The bash prompt gets one reference to a variable, set again before every
// prompt: a theme that rebuilds PS1 loses it and gets it back, and a saved PS1
// (a Python virtual environment) never holds an old value.
const bashSnippet = `# envmgr prompt (bash): show the active profile and the current config server.
__envmgr_prompt_home=@HOME@
__envmgr_prompt() {
  local ret=$?
@READ@  __envmgr_ps1="${profile:+envmgr:$profile }"
  if [ -n "$server" ]; then
    if [ "$access" = write ]; then
      __envmgr_ps1+=$'\001\e[31m\002'"cfg:$server!"$'\001\e[0m\002 '
    else
      __envmgr_ps1+="cfg:$server "
    fi
  fi
  case "${PS1-}" in
    *'${__envmgr_ps1-}'*) ;;
    *) PS1="${PS1-}"'${__envmgr_ps1-}' ;;
  esac
  return $ret
}
case "${PROMPT_COMMAND[*]:-}" in
  *__envmgr_prompt*) ;;
  *)
    if [[ "$(declare -p PROMPT_COMMAND 2>/dev/null)" == "declare -a"* ]]; then
      PROMPT_COMMAND+=(__envmgr_prompt)
    else
      # On a line of its own: the old value may end with a semicolon.
      PROMPT_COMMAND="${PROMPT_COMMAND-}"$'\n__envmgr_prompt'
    fi
    ;;
esac
`

// The zsh segment is literal text (it works without prompt_subst) between two
// markers that print nothing, so the previous one is found and removed wherever
// it is.
const zshSnippet = `# envmgr prompt (zsh): show the active profile and the current config server.
@SETHOME@
__envmgr_prompt() {
  local ret=$? bang=''
  [[ -o promptbang ]] && bang=1
  emulate -L zsh
  if [[ -z "${__envmgr_prompt_last-}" ]]; then
    # First prompt: go after everything the rest of .zshrc added, and let the
    # envmgr hook set the profile first if it was added later than this.
    typeset -g __envmgr_prompt_last=1
    add-zsh-hook -d precmd __envmgr_prompt
    add-zsh-hook precmd __envmgr_prompt
    if (( $+functions[__envmgr_hook] )); then __envmgr_hook; fi
  fi
@READ@  local mark='%{%}%{%}'
@TEXT@  local base="${(S)${RPROMPT-}//"$mark"*"$mark"/}"
  if [[ -n "$text" ]]; then
    base+="$mark${base:+ }$text$mark"
  fi
  typeset -g RPROMPT="$base"
  return $ret
}
autoload -Uz add-zsh-hook
add-zsh-hook precmd __envmgr_prompt
`

// zshText sets text to the zsh segment from what posixRead found.
const zshText = `  local text="${profile:+envmgr:$profile}"
  if [[ -n "$server" ]]; then
    text+="${text:+ }"
    if [[ "$access" == write ]]; then
      text+="%F{red}cfg:$server!%f"
    else
      text+="cfg:$server"
    fi
  fi
  # A "!" is doubled where the shell gives it a meaning (PROMPT_BANG).
  if [[ -n "$bang" ]]; then text="${text//'!'/!!}"; fi
`

// zshInfo is the zsh segment as a function, for a theme to call in its prompt.
// Names are filtered, so the only "%" sequences are the color ones.
const zshInfo = `@SETHOME@
envmgr_prompt_info() {
  local ret=$? bang=''
  [[ -o promptbang ]] && bang=1
  emulate -L zsh
@READ@@TEXT@  print -rn -- "$text"
  return $ret
}
`

// ZshParts returns the zsh code for an integration file: info defines
// envmgr_prompt_info, rprompt is what `envmgr prompt zsh` prints. home and goos
// are as in snippet.
func ZshParts(home, goos string) (info, rprompt string, err error) {
	if rprompt, err = snippet(shell.Zsh, home, goos); err != nil {
		return "", "", err
	}
	info, err = ZshFill(zshInfo, home, goos)
	return info, rprompt, err
}

// powershellSnippet is evaluated as a whole, like the envmgr hook. With the
// hook installed the hook stays the outermost prompt function and this one goes
// inside it: the hook looks for itself in the prompt function only, and runs
// before the profile is read here.
const powershellSnippet = `# envmgr prompt (PowerShell): show the active profile and the current config server.
$global:__envmgr_prompt_home = @HOME@
function global:__envmgr_prompt_text {
    $access = ''
    $server = $env:@SERVER@
    if (-not $server -and $env:@URL@) {
        $server = 'env-url'
    } elseif (-not $server) {
        $dir = $env:ENVMGR_HOME
        if (-not $dir) { $dir = $global:__envmgr_prompt_home }
        try {
            $file = [System.IO.Path]::Combine($dir, '@FILE@')
            if ([System.IO.File]::Exists($file)) {
                $words = @([System.IO.File]::ReadAllText($file).Trim() -split '\s+')
                $server = $words[0]
                if ($words.Count -gt 1) { $access = $words[1] }
            }
        } catch { }
    }
    $envProfile = "$env:ENVMGR_PROFILE" -creplace '[^A-Za-z0-9._-]', ''
    $server = "$server" -creplace '[^A-Za-z0-9._-]', ''
    $text = ''
    if ($envProfile) { $text += "envmgr:$envProfile " }
    if ($server) {
        if ($access -ceq 'write') {
            $on = ''; $off = ''
            if ($Host.UI.SupportsVirtualTerminal) { $on = [string][char]27 + '[31m'; $off = [string][char]27 + '[0m' }
            $text += $on + 'cfg:' + $server + '!' + $off + ' '
        } else {
            $text += "cfg:$server "
        }
    }
    return $text
}
& {
    $old = Get-Command prompt -CommandType Function -ErrorAction SilentlyContinue
    $prev = { "PS $($executionContext.SessionState.Path.CurrentLocation)$('>' * ($nestedPromptLevel + 1)) " }
    if ($old) { $prev = $old.ScriptBlock }
    $hooked = $prev.ToString() -match '__envmgr_hook'
    if ($hooked) { $prev = $global:__envmgr_orig_prompt }
    if ($prev.ToString() -match '__envmgr_prompt_text') { return }
    # The previous prompt runs first, so it sees $? as the last command left it.
    $new = {
        $out = & $prev
        $text = __envmgr_prompt_text
        if (-not $text) { return $out }
        $shown = ''
        foreach ($o in @($out)) { $shown = "$o"; break }
        if ($shown.Contains($text)) { return $shown }
        return $shown + $text
    }.GetNewClosure()
    if ($hooked) { $global:__envmgr_orig_prompt = $new } else { Set-Item -Path function:global:prompt -Value $new }
}
`

// fishCore reads and shows the names in fish, with builtins only. The read
// function sets profile, server and access in the scope of its caller.
const fishCore = `function __envmgr_prompt_read --no-scope-shadowing
    set profile (string replace -ra '[^@CHARS@]' '' -- "$ENVMGR_PROFILE")
    set server "$@SERVER@"
    set access ''
    if test -z "$server"; and test -n "$@URL@"
        set server env-url
    else if test -z "$server"
        set -l dir $__envmgr_prompt_home
        if test -n "$ENVMGR_HOME"
            set dir "$ENVMGR_HOME"
        end
        set -l file "$dir/@FILE@"
        if test -f "$file"; and test -r "$file"
            set -l line
            read -l line <"$file"
            set -l words (string split -n ' ' -- (string replace -ra '[\t\r]' ' ' -- "$line"))
            set server "$words[1]"
            set access "$words[2]"
        end
    end
    set server (string replace -ra '[^@CHARS@]' '' -- "$server")
end
function __envmgr_prompt_segment
    set -l ret $status
    set -l profile
    set -l server
    set -l access
    __envmgr_prompt_read
    if test -n "$profile"
        printf 'envmgr:%s' $profile
    end
    if test -n "$server"
        if test -n "$profile"
            printf ' '
        end
        if test "$access" = write
            set_color red
            printf 'cfg:%s!' $server
            set_color normal
        else
            printf 'cfg:%s' $server
        end
    end
    return $ret
end
# A prompt cut short (Ctrl-C) must not silence the ones after it.
function __envmgr_prompt_reset --on-event fish_prompt
    set -e __envmgr_in_prompt
end
function __envmgr_prompt_status
    return $argv[1]
end
# Puts the segment after the right prompt that exists now. Each call keeps that
# prompt under a new name, so wrapping can never make a function call itself,
# and only the outermost wrapper prints.
function __envmgr_prompt_install
    if functions -q fish_right_prompt
        if string match -q -- '*__envmgr_prompt_segment*' (functions fish_right_prompt | string collect)
            return
        end
    end
    set -l orig ''
    if functions -q fish_right_prompt
        set -l n 1
        while functions -q __envmgr_right_$n
            set n (math $n + 1)
        end
        set orig __envmgr_right_$n
        functions -c fish_right_prompt $orig
        functions -e fish_right_prompt
    end
    function fish_right_prompt --inherit-variable orig
        set -l ret $status
        set -l outer 0
        if not set -q __envmgr_in_prompt
            set -g __envmgr_in_prompt
            set outer 1
        end
        set -l before
        if test -n "$orig"
            __envmgr_prompt_status $ret
            set before ($orig)
        end
        if test (count $before) -gt 0
            printf '%s' (string join \n -- $before | string collect)
        end
        if test $outer = 1
            set -e __envmgr_in_prompt
            set -l segment (__envmgr_prompt_segment | string collect)
            if test -n "$segment"
                if test (count $before) -gt 0
                    printf ' '
                end
                printf '%s' $segment
            end
        end
    end
end
`

// The fish prompt wraps the right prompt at the first prompt, after all of
// config.fish has run.
const fishSnippet = `# envmgr prompt (fish): show the active profile and the current config server.
@SETHOME@
@FISHCORE@function __envmgr_prompt_start --on-event fish_prompt
    functions -e __envmgr_prompt_start
    __envmgr_prompt_install
end
`
