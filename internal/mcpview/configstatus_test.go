package mcpview

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

func TestConfigStatus(t *testing.T) {
	env := seedViewEnv(t)
	ctx := context.Background()

	out, e := ConfigStatus(ctx, env, ConfigStatusIn{})
	if e != nil {
		t.Fatal(e)
	}
	if len(out.Profiles) != 1 {
		t.Fatalf("profiles = %+v, want only remote", out.Profiles)
	}
	p := out.Profiles[0]
	if p.Name != "remote" || p.App != "app1" || p.Env != "dev" || p.Untrusted.Server != viewServer || p.KeyChecked {
		t.Errorf("status = %+v", p)
	}
	want := ConfigCacheView{Present: true, FetchedAt: "2026-12-22T11:58:30Z", AgeSeconds: 90, VarCount: 4}
	if p.Cache != want {
		t.Errorf("cache = %+v, want %+v", p.Cache, want)
	}

	one, e := ConfigStatus(ctx, env, ConfigStatusIn{Name: "remote"})
	if e != nil || len(one.Profiles) != 1 || one.Profiles[0] != p {
		t.Errorf("by name = %+v %v", one, e)
	}
}

func TestConfigStatusNoCache(t *testing.T) {
	env := seedViewEnv(t)
	env.ConfigCache = nil
	out, e := ConfigStatus(context.Background(), env, ConfigStatusIn{Name: "remote"})
	if e != nil {
		t.Fatal(e)
	}
	if out.Profiles[0].Cache != (ConfigCacheView{}) {
		t.Errorf("cache = %+v, want absent", out.Profiles[0].Cache)
	}
	b, _ := json.Marshal(out)
	if !strings.Contains(string(b), `"present":false`) || !strings.Contains(string(b), `"keyChecked":false`) {
		t.Errorf("JSON = %s", b)
	}

	// A cache that has no entry for the target is also absent.
	env.ConfigCache = fakeConfigCache{server: "https://other.example.com", app: "app1", env: "dev"}
	out, _ = ConfigStatus(context.Background(), env, ConfigStatusIn{})
	if out.Profiles[0].Cache.Present {
		t.Errorf("cache for another target reported present")
	}
}

func TestConfigStatusEmpty(t *testing.T) {
	env := Env{Store: &profile.Store{Dir: t.TempDir()}}
	out, e := ConfigStatus(context.Background(), env, ConfigStatusIn{})
	if e != nil {
		t.Fatal(e)
	}
	if b, _ := json.Marshal(out); string(b) != `{"profiles":[]}` {
		t.Errorf("got %s", b)
	}
}

func TestConfigStatusErrors(t *testing.T) {
	env := seedViewEnv(t)
	ctx := context.Background()
	_, e := ConfigStatus(ctx, env, ConfigStatusIn{Name: "dev"})
	wantCode(t, "not a config profile", e, CodeInvalidArgument)
	_, e = ConfigStatus(ctx, env, ConfigStatusIn{Name: "missing"})
	wantCode(t, "missing", e, CodeNotFound)
	for _, n := range badNames {
		_, e := ConfigStatus(ctx, env, ConfigStatusIn{Name: n})
		wantCode(t, fmt.Sprintf("name %q", n), e, CodeInvalidArgument)
		if strings.Contains(e.Message, n) {
			t.Errorf("name %q echoed in %q", n, e.Message)
		}
	}
}

func TestConfigStatusFutureFetch(t *testing.T) {
	env := seedViewEnv(t)
	c := env.ConfigCache.(fakeConfigCache)
	c.at = env.Clock().Add(3600e9) // clock skew: fetched "in the future"
	env.ConfigCache = c
	out, e := ConfigStatus(context.Background(), env, ConfigStatusIn{Name: "remote"})
	if e != nil {
		t.Fatal(e)
	}
	if out.Profiles[0].Cache.AgeSeconds != 0 || !out.Profiles[0].Cache.Present {
		t.Errorf("cache = %+v", out.Profiles[0].Cache)
	}
}
