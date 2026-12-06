package envmgr

import (
	"context"
	"os"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// The child's inventory operation reports whether the machine's package file
// exists. The probe lives here, in the root command package, because
// internal/remote (and commands/envmgr/agent and join) must not depend on
// the package code; internal/packages/imports_test.go enforces that rule.
func init() {
	remote.InventoryPackagesProbe = func(ctx context.Context, homeDir string) (bool, error) {
		svc := &packages.Service{HomeDir: homeDir, Environ: os.Environ()}
		rep, err := svc.Check(ctx, packages.CheckRequest{})
		if err != nil {
			return false, err
		}
		return rep.Parsed, nil
	}
}
