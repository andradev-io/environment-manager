package configsrc

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// Env-gated contract test against a real config server (the image the lab
// pins, seeded from lab/demo-config with the read-only key lab-bootstrap
// makes: apps demo-app and lab-check, environments dev and stg). CI runs it
// in the config-server-contract job; by hand:
//
//	ENVMGR_TEST_CONFIG_SERVER_URL=http://127.0.0.1:8080 \
//	ENVMGR_TEST_CONFIG_API_KEY=<read key> \
//	go test -count=1 -run TestContractRealServerStatusMatrix ./internal/configsrc
const (
	envTestServerURL = "ENVMGR_TEST_CONFIG_SERVER_URL"
	envTestAPIKey    = "ENVMGR_TEST_CONFIG_API_KEY"
)

func TestContractRealServerStatusMatrix(t *testing.T) {
	rawURL, apiKey := os.Getenv(envTestServerURL), os.Getenv(envTestAPIKey)
	if rawURL == "" || apiKey == "" {
		t.Skipf("set %s and %s to run against a real config server", envTestServerURL, envTestAPIKey)
	}
	server, err := NormalizeServer(rawURL)
	if err != nil {
		t.Fatalf("%s: %v", envTestServerURL, err)
	}
	// The key reaches the client the way a user's does: from
	// $ENVMGR_CONFIG_API_KEY, sent only because the server is listed as
	// trusted. No credential store is touched.
	keyring.MockInit()
	t.Setenv(EnvServer, "")
	t.Setenv(EnvTrustedServers, server)
	t.Setenv(EnvAPIKey, apiKey)
	t.Setenv(EnvTimeout, "10s")
	key, from, err := FindKey(server, "demo-app", "dev")
	if err != nil || key != apiKey || from != "$"+EnvAPIKey {
		t.Fatalf("key lookup through the trusted list: from=%q err=%v", from, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := &Client{}

	t.Run("200 seeded demo-app/dev, default merged with dev", func(t *testing.T) {
		res, err := c.Fetch(ctx, server, "demo-app", "dev", key)
		if err != nil {
			t.Fatal(err)
		}
		// lab/demo-config/demo-app/default.json under dev.json; nested keys
		// come out as A__B.
		want := map[string]string{
			"APP_NAME":   "demo-app",
			"MY_API_URL": "https://api.dev.example.invalid",
			"DB__HOST":   "db.dev.example.invalid",
			"DB__PORT":   "5432",
		}
		for k, v := range want {
			if res.Vars[k] != v {
				t.Errorf("%s = %q, want %q (all: %v)", k, res.Vars[k], v, res.Vars)
			}
		}
		if len(res.Skipped) != 0 {
			t.Errorf("skipped names on seeded data: %v", res.Skipped)
		}
	})

	t.Run("200 seeded demo-app/stg", func(t *testing.T) {
		res, err := c.Fetch(ctx, server, "demo-app", "stg", key)
		if err != nil || res.Vars["MY_API_URL"] != "https://api.stg.example.invalid" {
			t.Fatalf("vars=%v err=%v", res.Vars, err)
		}
	})

	t.Run("format=env body parses the same as Fetch", func(t *testing.T) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/config/demo-app/dev?format=env", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Api-Key", key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d err %v", resp.StatusCode, err)
		}
		vars, skipped, err := ParseEnv(string(body))
		if err != nil {
			t.Fatalf("the server's format=env body does not parse: %v\n%s", err, snippet(body))
		}
		if len(skipped) != 0 || vars["APP_NAME"] != "demo-app" || vars["DB__PORT"] != "5432" {
			t.Fatalf("vars=%v skipped=%v", vars, skipped)
		}
		res, err := c.Fetch(ctx, server, "demo-app", "dev", key)
		if err != nil || len(res.Vars) != len(vars) {
			t.Fatalf("Fetch gave %v, raw parse gave %v (%v)", res.Vars, vars, err)
		}
	})

	t.Run("404 unknown environment", func(t *testing.T) {
		// lab-check has no stg.json, though stg is declared and in the key's
		// scope: the server has no fallback to defaults.
		_, err := c.Fetch(ctx, server, "lab-check", "stg", key)
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("want ErrNotFound, got %v", err)
		}
		var un *Unavailable
		if errors.As(err, &un) {
			t.Fatalf("404 must not be Unavailable (no cache fallback): %v", err)
		}
	})

	t.Run("401 bad key", func(t *testing.T) {
		bad := "envmgr-contract-not-a-key"
		_, err := c.Fetch(ctx, server, "demo-app", "dev", bad)
		if !errors.Is(err, ErrAuth) || !strings.Contains(err.Error(), "HTTP 401") {
			t.Fatalf("want ErrAuth with HTTP 401, got %v", err)
		}
		if strings.Contains(err.Error(), apiKey) {
			t.Fatal("the error names the real key")
		}
	})

	t.Run("403 app/env outside the key", func(t *testing.T) {
		// Lab case 3.8: the read key covers dev and stg only.
		_, err := c.Fetch(ctx, server, "demo-app", "prod", key)
		if !errors.Is(err, ErrAuth) {
			t.Fatalf("want ErrAuth, got %v", err)
		}
		if strings.Contains(err.Error(), apiKey) {
			t.Fatal("the error names the key")
		}
	})
}
