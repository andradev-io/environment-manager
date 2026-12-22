package mcpview

import (
	"context"
	"encoding/json"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/buildinfo"
	"github.com/andradev-io/environment-manager/internal/selected"
)

func TestOverview(t *testing.T) {
	env := seedViewEnv(t)
	env.Grants = map[string]bool{"hub": true, "gopass": false, "alpha": true}
	ctx := context.Background()

	out, e := Overview(ctx, env, OverviewIn{})
	if e != nil {
		t.Fatal(e)
	}
	if out.Version != buildinfo.Version || out.OS != runtime.GOOS || out.Arch != runtime.GOARCH {
		t.Errorf("platform = %q %q %q", out.Version, out.OS, out.Arch)
	}
	if out.ProfileCount != 3 {
		t.Errorf("profileCount = %d, want 3", out.ProfileCount)
	}
	if !reflect.DeepEqual(out.Grants, []string{"alpha", "hub"}) {
		t.Errorf("grants = %v", out.Grants)
	}
	b, _ := json.Marshal(out)
	if !strings.Contains(string(b), `"selected":null`) {
		t.Errorf("no selection should be null: %s", b)
	}

	if err := env.Selected.SetScoped("dev", selected.Scopes{Env: true}); err != nil {
		t.Fatal(err)
	}
	out, e = Overview(ctx, env, OverviewIn{})
	if e != nil {
		t.Fatal(e)
	}
	if out.Selected == nil || out.Selected.Profile != "dev" || !out.Selected.EnvScope || out.Selected.HostsScope || out.Selected.UpdatedAt == "" {
		t.Errorf("selected = %+v", out.Selected)
	}
}

func TestOverviewNoGrants(t *testing.T) {
	env := seedViewEnv(t)
	env.Grants = nil
	out, e := Overview(context.Background(), env, OverviewIn{})
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(out)
	if !strings.Contains(string(b), `"grants":[]`) {
		t.Errorf("grants should be an empty list: %s", b)
	}
}
