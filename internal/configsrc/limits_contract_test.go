package configsrc

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// bodyOfSize is a valid ?format=env body of exactly n bytes: one variable and
// a comment line padding it out.
func bodyOfSize(t *testing.T, n int) string {
	t.Helper()
	head := "A=1\n#"
	if n < len(head)+1 {
		t.Fatalf("size %d too small", n)
	}
	return head + strings.Repeat("x", n-len(head)-1) + "\n"
}

// The documented cap: a body larger than 1 MiB is refused whole (no partial
// parse), a body of exactly 1 MiB is accepted.
func TestFetchRejectsBodyOverOneMiB(t *testing.T) {
	size := 0
	_, base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(bodyOfSize(t, size)))
	})
	c := &Client{}

	size = maxBody
	res, err := c.Fetch(context.Background(), base, "a", "b", "k")
	if err != nil || res.Vars["A"] != "1" {
		t.Fatalf("exactly 1 MiB must be accepted: %v %v", res.Vars, err)
	}

	size = maxBody + 1
	res, err = c.Fetch(context.Background(), base, "a", "b", "k")
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("1 MiB + 1 byte must be refused, got vars=%v err=%v", res.Vars, err)
	}
	if res.Vars != nil {
		t.Fatalf("an oversized body must not return any variable: %v", res.Vars)
	}
	var un *Unavailable
	if errors.As(err, &un) {
		t.Fatalf("an oversized body is a hard error, not Unavailable (it must not fall back to the cache): %v", err)
	}

	size = 4 * maxBody
	if _, err := c.Fetch(context.Background(), base, "a", "b", "k"); err == nil {
		t.Fatal("4 MiB accepted")
	}
}

// ENVMGR_CONFIG_TIMEOUT that is empty, not a Go duration, negative or zero
// falls back to the 5 s default; a valid positive duration is used.
func TestTimeoutEnvInvalidFallsBackToDefault(t *testing.T) {
	for _, v := range []string{"", "garbage", "10", "-1s", "-5ms", "0", "0s", " 2s", "1 s"} {
		t.Run("value="+v, func(t *testing.T) {
			t.Setenv(EnvTimeout, v)
			if got := timeout(); got != DefaultTimeout {
				t.Fatalf("timeout() with %q = %v, want the default %v", v, got, DefaultTimeout)
			}
			if got := (&Client{}).http("").Timeout; got != DefaultTimeout {
				t.Fatalf("client timeout with %q = %v, want %v", v, got, DefaultTimeout)
			}
		})
	}
	for v, want := range map[string]time.Duration{"250ms": 250 * time.Millisecond, "10s": 10 * time.Second, "1m": time.Minute} {
		t.Setenv(EnvTimeout, v)
		if got := timeout(); got != want {
			t.Errorf("timeout() with %q = %v, want %v", v, got, want)
		}
	}
	// A client given by the caller keeps its own timeout.
	t.Setenv(EnvTimeout, "1s")
	own := &http.Client{Timeout: 42 * time.Second}
	if got := (&Client{HTTP: own}).http(""); got != own {
		t.Fatal("a caller's http.Client must be used as is")
	}
}

// ENVMGR_CONFIG_URL is the server when --server is empty; the flag wins; the
// value is validated and normalized like a flag.
func TestServerFromFlagAndConfigURLEnv(t *testing.T) {
	t.Setenv(EnvServer, "")
	if _, err := ServerFromFlag(""); err == nil || !strings.Contains(err.Error(), EnvServer) {
		t.Fatalf("neither flag nor env: %v", err)
	}

	t.Setenv(EnvServer, "https://cfg.example.com/api/")
	if got, err := ServerFromFlag(""); err != nil || got != "https://cfg.example.com/api" {
		t.Fatalf("env server: %q %v", got, err)
	}
	if got, err := ServerFromFlag("https://flag.example.com"); err != nil || got != "https://flag.example.com" {
		t.Fatalf("the flag must win over the env: %q %v", got, err)
	}

	for _, bad := range []string{"http://cfg.example.com", "cfg.example.com", "https://u:p@cfg.example.com", "https://cfg.example.com/?k=v"} {
		t.Setenv(EnvServer, bad)
		if got, err := ServerFromFlag(""); err == nil {
			t.Errorf("env %q accepted as %q", bad, got)
		}
	}
	// A bad env does not matter when the flag is given.
	t.Setenv(EnvServer, "not a url")
	if got, err := ServerFromFlag("http://127.0.0.1:9"); err != nil || got != "http://127.0.0.1:9" {
		t.Fatalf("flag with a bad env: %q %v", got, err)
	}
}

// ENVMGR_CONFIG_URL also decides where $ENVMGR_CONFIG_API_KEY may go: an
// invalid value trusts nothing, and the comparison is on the normalized URL
// (path included).
func TestConfigURLEnvTrustIsNormalized(t *testing.T) {
	keyring.MockInit()
	t.Setenv(EnvAPIKey, "ci-key")
	t.Setenv(EnvTrustedServers, "")

	t.Setenv(EnvServer, "https://cfg.example.com/api/")
	if k, _, err := FindKey("https://cfg.example.com/api", "a", "b"); err != nil || k != "ci-key" {
		t.Fatalf("trailing slash must not matter: %q %v", k, err)
	}
	if _, _, err := FindKey("https://cfg.example.com", "a", "b"); !errors.Is(err, ErrEnvKeyUntrusted) {
		t.Fatalf("another path on the same host is another server: %v", err)
	}
	t.Setenv(EnvServer, "http://cfg.example.com") // refused by NormalizeServer
	if _, _, err := FindKey("http://cfg.example.com", "a", "b"); !errors.Is(err, ErrEnvKeyUntrusted) {
		t.Fatalf("an invalid ENVMGR_CONFIG_URL must trust nothing: %v", err)
	}
}

// Current behaviour, documented: plain http is accepted for "localhost" and
// any "*.localhost" name, on the name alone. Nothing checks that the name
// resolves to a loopback address (RFC 6761 says it should; most resolvers
// do, but /etc/hosts or a DNS server can map it anywhere). Names that only
// start with "localhost" are refused.
func TestLocalhostSubdomainsOverPlainHTTP(t *testing.T) {
	accepted := []string{
		"http://localhost",
		"http://LOCALHOST:8080",
		"http://config.localhost",
		"http://a.b.config.localhost:5000/base/",
		"HTTP://CONFIG.LOCALHOST",
		"http://127.0.0.2:8080", // the whole 127/8 block is loopback
		"http://[::1]",
	}
	for _, in := range accepted {
		if _, err := NormalizeServer(in); err != nil {
			t.Errorf("NormalizeServer(%q) refused (current behaviour accepts it): %v", in, err)
		}
	}
	refused := []string{
		"http://localhost.example.com",
		"http://localhostx",
		"http://xlocalhost",
		"http://config.localhost.example.com",
		"http://localhost.",
		"http://0.0.0.0:8080",
		"http://[::]:8080",
		"http://10.0.0.1",
	}
	for _, in := range refused {
		if got, err := NormalizeServer(in); err == nil {
			t.Errorf("NormalizeServer(%q) = %q, want refused", in, got)
		}
	}
}

// Cache entries hold values that may be secrets: the file is 0600 and its
// folder 0700. Windows has no such modes.
func TestCacheFileMode0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not POSIX on Windows")
	}
	dir := t.TempDir()
	c := Cache{Dir: dir}
	if err := c.Put("https://s", "a", "b", map[string]string{"K": "v"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	p := c.path("https://s", "a", "b")
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if m := fi.Mode().Perm(); m != 0o600 {
		t.Errorf("cache file mode %o, want 600", m)
	}
	di, err := os.Stat(filepath.Dir(p))
	if err != nil {
		t.Fatal(err)
	}
	if m := di.Mode().Perm(); m&0o077 != 0 {
		t.Errorf("cache folder mode %o is open to group or others", m)
	}
	// A second Put (rename over the old file) keeps the mode.
	if err := c.Put("https://s", "a", "b", map[string]string{"K": "w"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if fi, err = os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("after a rewrite: mode %v err %v", fi.Mode().Perm(), err)
	}
	if _, err := os.Stat(p + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temporary file left behind: %v", err)
	}
}
