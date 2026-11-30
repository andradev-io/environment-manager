package packages_test

import (
	"testing"

	"github.com/andradev-io/environment-manager/commands/envmgr"
)

func TestRegisteredOnTheRoot(t *testing.T) {
	root := envmgr.CreateCommand()
	cmd, _, err := root.Find([]string{"packages", "plan"})
	if err != nil || cmd.Name() != "plan" || cmd.Parent().Name() != "packages" {
		t.Fatalf("packages plan not registered: %v %v", cmd, err)
	}
	for _, sub := range [][]string{{"packages", "search"}, {"packages", "check"}, {"packages", "adopt"}, {"packages", "install"}, {"packages", "catalog", "build"}, {"packages", "catalog", "validate"}} {
		if c, _, err := root.Find(sub); err != nil || c.Name() != sub[len(sub)-1] {
			t.Errorf("%v not registered: %v", sub, err)
		}
	}
}
