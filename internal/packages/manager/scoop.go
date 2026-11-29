package manager

import (
	"fmt"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// powershellRel is Windows PowerShell under %SystemRoot%.
const powershellRel = `System32\WindowsPowerShell\v1.0\powershell.exe`

// scoop: <SystemRoot>\System32\WindowsPowerShell\v1.0\powershell.exe
// -NoProfile [-NonInteractive] -File <scoop.ps1> install <bucket>/<id>
//
// Never cmd.exe and never scoop's .cmd shim. -NonInteractive only when
// Mode.Unattended. The execution policy is never overridden. The bucket must
// already be added (envmgr never adds one).
type scoop struct{ systemRoot string }

func (scoop) Name() pkgid.Manager { return pkgid.Scoop }
func (scoop) NeedsRoot() bool     { return false }

// PowerShellPath returns Windows PowerShell's full path under systemRoot, or
// an error (matching ErrUnavailable) when systemRoot is not a clean absolute
// Windows path.
func PowerShellPath(systemRoot string) (string, error) {
	root := strings.TrimRight(systemRoot, `\`)
	if root == "" {
		return "", fmt.Errorf("%w: SystemRoot is not set, so Windows PowerShell cannot be found", ErrUnavailable)
	}
	p := root + `\` + powershellRel
	if err := checkWindowsPath(pkgid.Scoop, p, "powershell.exe"); err != nil {
		return "", fmt.Errorf("%w: SystemRoot %s is not a clean absolute path", ErrUnavailable, quote(systemRoot))
	}
	return p, nil
}

func (d scoop) Install(info platform.ManagerInfo, s catalog.Source, mode Mode) (Command, error) {
	if err := checkCommon(d, info, s, mode); err != nil {
		return Command{}, err
	}
	if err := checkWindowsPath(pkgid.Scoop, info.Path, "scoop.ps1"); err != nil {
		return Command{}, err
	}
	ps, err := PowerShellPath(d.systemRoot)
	if err != nil {
		return Command{}, err
	}
	args := []string{"-NoProfile"}
	if mode.Unattended {
		args = append(args, "-NonInteractive")
	}
	args = append(args, "-File", info.Path, "install", s.Bucket+"/"+s.ID)
	return Command{Path: ps, Args: args, Elevate: d.NeedsRoot()}, nil
}
