package parent

import (
	ctx "context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Behind a proxy the panel speaks plain HTTP, answers only what the proxy
// forwards from https, and follows the rules of a non-loopback address.
func TestServeBehindProxy(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	s := startServe(t, "--web", "--web-addr", "127.0.0.1:0", "--web-behind-proxy", "127.0.0.1")
	s.waitFor(t, setupWarning(proxiedPanelHost))
	out := s.out.String()
	m := regexp.MustCompile(`admin panel on http://(\S+), answering only the proxy \(127\.0\.0\.1\)`).FindStringSubmatch(out)
	code := regexp.MustCompile(`envmgr admin setup code: (\S+) \(valid until \S+; open https://<the panel's name on your proxy>/setup\)`).FindStringSubmatch(out)
	if m == nil || code == nil {
		t.Fatalf("no panel or setup line:\n%s", out)
	}
	call := func(method, path, body, proto, origin string) int {
		t.Helper()
		r, err := http.NewRequest(method, "http://"+m[1]+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Host = "panel.test"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Forwarded-For", "192.0.2.9")
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := call(http.MethodGet, "/", "", "https", ""); got != http.StatusOK && got != http.StatusFound && got != http.StatusSeeOther {
		t.Errorf("the page through the proxy: %d", got)
	}
	for _, proto := range []string{"", "http"} {
		if got := call(http.MethodGet, "/api/v1/setup", "", proto, ""); got != http.StatusForbidden {
			t.Errorf("forwarded proto %q: %d, want 403", proto, got)
		}
	}
	start := `{"code":"` + code[1] + `"}`
	if got := call(http.MethodPost, "/api/v1/setup/start", start, "https", "https://evil.test"); got != http.StatusForbidden {
		t.Errorf("setup from another origin: %d, want 403", got)
	}
	if got := call(http.MethodPost, "/api/v1/setup/start", start, "https", "https://panel.test"); got != http.StatusOK {
		t.Errorf("setup at the proxy's name: %d, want 200", got)
	}
}

func TestServeBehindProxyRefusals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		want  string
		noWeb bool
	}{
		{"with a certificate", []string{"--web-addr", "127.0.0.1:0", "--web-behind-proxy", "10.0.0.7", "--web-cert", "c", "--web-key", "k"}, "uses no certificate", false},
		{"without the panel", []string{"--web-behind-proxy", "10.0.0.7"}, "needs --web", true},
		{"without an address", []string{"--web-behind-proxy", "10.0.0.7"}, "needs --web-addr", false},
		{"a name", []string{"--web-addr", "127.0.0.1:0", "--web-behind-proxy", "proxy.lan"}, "not an IP address", false},
		{"everyone", []string{"--web-addr", "127.0.0.1:0", "--web-behind-proxy", "0.0.0.0/0"}, "every address", false},
		{"empty", []string{"--web-addr", "127.0.0.1:0", "--web-behind-proxy", ""}, "needs the proxy's address", false},
		{"no admin and --no-setup, on loopback too", []string{"--web-addr", "127.0.0.1:0", "--web-behind-proxy", "127.0.0.1", "--no-setup"}, "refusing to bind web listener to 127.0.0.1:0 for a reverse proxy: no admin exists and --no-setup is set", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENVMGR_HOME", t.TempDir())
			fakeSystemSignals(t)
			var out syncBuffer
			err := runContext(ctx.Background(), &out, append([]string{"parent", "serve", "--addr", "127.0.0.1:0", "--web=" + strconv.FormatBool(!tc.noWeb)}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("serve: %v, want %q\n%s", err, tc.want, out.String())
			}
		})
	}
}
