package configsrc

import "strings"

// unsafeNames are variables a config server may not set. They change how
// shells, loaders and common tools run code (a prompt hook applies them at the
// next prompt, `envmgr run` hands them to a child), so a server that names one
// could run code on the machine. A profile's own local variables are not
// filtered: the user wrote those, and they win over the server's.
var unsafeNames = map[string]bool{
	// where programs are found
	"PATH": true, "PATHEXT": true, "PSMODULEPATH": true, "CDPATH": true,
	"HOME": true, "USERPROFILE": true, "APPDATA": true, "LOCALAPPDATA": true,
	"TMPDIR": true, "TEMP": true, "TMP": true, "COMSPEC": true,
	"SYSTEMROOT": true, "WINDIR": true, "SHELL": true,
	// shell start-up and prompt
	"PROMPT_COMMAND": true, "PS0": true, "PS1": true, "PS2": true, "PS4": true,
	"BASH_ENV": true, "ENV": true, "ZDOTDIR": true, "IFS": true,
	"SHELLOPTS": true, "BASHOPTS": true, "PROMPT": true,
	// language runtimes
	"NODE_OPTIONS": true, "PYTHONSTARTUP": true, "PYTHONPATH": true, "PYTHONHOME": true,
	"PERL5OPT": true, "PERL5LIB": true, "RUBYOPT": true, "RUBYLIB": true,
	"JAVA_TOOL_OPTIONS": true, "_JAVA_OPTIONS": true, "JDK_JAVA_OPTIONS": true,
	"DOTNET_STARTUP_HOOKS": true, "OPENSSL_CONF": true,
	// helpers other programs spawn
	"GIT_SSH": true, "GIT_SSH_COMMAND": true, "GIT_EXEC_PATH": true,
	"GIT_ASKPASS": true, "SSH_ASKPASS": true, "GIT_PAGER": true, "PAGER": true,
	"EDITOR": true, "VISUAL": true, "BROWSER": true,
}

var unsafePrefixes = []string{"LD_", "DYLD_", "GIT_CONFIG_", "COR_", "CORECLR_"}

// Unsafe reports whether a config server may not set the variable name. The
// match ignores case, since Windows variable names do.
func Unsafe(name string) bool {
	up := strings.ToUpper(name)
	if unsafeNames[up] {
		return true
	}
	for _, p := range unsafePrefixes {
		if strings.HasPrefix(up, p) {
			return true
		}
	}
	return false
}
