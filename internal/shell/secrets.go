package shell

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// ErrCmdSecrets is why cmd never activates a profile with secret references.
var ErrCmdSecrets = errors.New("cmd cannot activate them: cmd activation goes through a temporary .cmd file, which would store the secret values on disk")

// RefuseCmdSecrets returns an error when shell k is cmd and p has secret
// references. Call it before reading any secret.
func RefuseCmdSecrets(k Kind, p profile.Profile) error {
	if k != Cmd || !p.HasSecrets() {
		return nil
	}
	names := make([]string, 0, len(p.Secrets))
	for n := range p.Secrets {
		names = append(names, n)
	}
	sort.Strings(names)
	return fmt.Errorf("profile %q has secret references (%s); %w. Run a command with them instead: envmgr run %s -- <command> (or activate it from PowerShell)",
		p.Name, strings.Join(names, ", "), ErrCmdSecrets, p.Name)
}

// EvalCommand returns the one-liner that makes shell k evaluate the stdout of
// cmdline (which must already contain --shell when needed).
func EvalCommand(k Kind, cmdline string) string {
	switch k {
	case Fish:
		return cmdline + " | source"
	case PowerShell:
		return cmdline + " | Invoke-Expression"
	case Cmd:
		return cmdline + ` > "%TEMP%\envmgr.cmd" && "%TEMP%\envmgr.cmd"`
	default:
		return `eval "$(` + cmdline + `)"`
	}
}
