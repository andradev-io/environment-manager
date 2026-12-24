package configsrc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const rawDoc = `{
  "host": "h.example",
  "ratio": 1.50,
  "big": 12345678901234567890,
  "on": true,
  "nil": null,
  "empty": "",
  "multi": "a\nb",
  "database": {
    "connectionString": "Server=x;Pw=fake",
    "pool": {"z": 1, "a": 2}
  },
  "list": [1, {"name": "two"}],
  "a.b": "dotted",
  "a": {"b": "nested", "c": "deep"},
  "x": {"y.z": "inner"}
}`

func rawServer(t *testing.T, status int, body string, check func(*http.Request)) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if check != nil {
			check(r)
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func TestFetchRawPassesTheAnswerThrough(t *testing.T) {
	for format, body := range map[string]string{
		// PATH and a.b would be skipped in a profile; here the text is only shown.
		FormatEnv:  "database__pool__max=5\na.b=dotted\nPATH=/x\n",
		FormatJSON: rawDoc,
		FormatYAML: "database:\n  pool:\n    max: 5\n",
	} {
		t.Run(format, func(t *testing.T) {
			url := rawServer(t, 200, body, func(r *http.Request) {
				if r.URL.Path != "/config/app/dev" || r.URL.RawQuery != "format="+format || r.Header.Get("X-Api-Key") != testKey {
					t.Errorf("unexpected request %s", r.URL)
				}
			})
			got, err := (&Client{}).FetchRaw(context.Background(), url, "app", "dev", testKey, format)
			if err != nil || string(got) != body {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestFetchRawRefusals(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
		format string
		want   error
	}{
		"not found":    {404, "", FormatJSON, ErrNotFound},
		"unauthorized": {401, testKey, FormatJSON, ErrAuth},
		"forbidden":    {403, testKey, FormatYAML, ErrAuth},
		"server error": {500, testKey, FormatEnv, nil},
		"key echoed":   {400, "invalid key " + testKey, FormatJSON, nil},
		"html as json": {200, "<html>" + testKey, FormatJSON, nil},
		"html as env":  {200, "<html>" + testKey, FormatEnv, nil},
		"html as yaml": {200, "<html>" + testKey, FormatYAML, nil},
		"too large":    {200, strings.Repeat("#", maxBody+1), FormatEnv, nil},
		"bad format":   {200, "{}", "toml", nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := (&Client{}).FetchRaw(context.Background(), rawServer(t, c.status, c.body, nil), "app", "dev", testKey, c.format)
			if err == nil || got != nil {
				t.Fatalf("got %q, %v", got, err)
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Errorf("error %v is not %v", err, c.want)
			}
			if strings.Contains(err.Error(), testKey) {
				t.Errorf("the key is in the error: %v", err)
			}
		})
	}
}

func TestFetchRawDoesNotFollowRedirects(t *testing.T) {
	target := rawServer(t, 200, "{}", func(*http.Request) { t.Error("the redirect was followed") })
	s := httptest.NewServer(http.RedirectHandler(target, http.StatusFound))
	defer s.Close()
	if _, err := (&Client{}).FetchRaw(context.Background(), s.URL, "app", "dev", testKey, FormatJSON); err == nil {
		t.Fatal("no error for a redirect")
	}
}

func TestLookupJSON(t *testing.T) {
	for path, want := range map[string]string{
		"host":                      "h.example",
		"ratio":                     "1.50",
		"big":                       "12345678901234567890",
		"on":                        "true",
		"nil":                       "null",
		"empty":                     "",
		"multi":                     "a\nb",
		"database.connectionString": "Server=x;Pw=fake",
		"database.pool":             "{\n  \"z\": 1,\n  \"a\": 2\n}",
		"list.0":                    "1",
		"list.1.name":               "two",
		"a.b":                       "dotted",
		"a.c":                       "deep",
		"x.y.z":                     "inner",
	} {
		if got, err := LookupJSON([]byte(rawDoc), path); err != nil || got != want {
			t.Errorf("%s: got %q, %v; want %q", path, got, err, want)
		}
	}
	for _, path := range []string{"", ".", "Host", "nope", "host.x", "database.", ".host", "list.2", "list.-1", "list.01"} {
		if got, err := LookupJSON([]byte(rawDoc), path); !errors.Is(err, ErrNoConfigKey) {
			t.Errorf("%q: got %q, %v", path, got, err)
		}
	}
	if _, err := LookupJSON([]byte(`"text"`), "host"); !errors.Is(err, ErrNoConfigKey) {
		t.Errorf("scalar document: %v", err)
	}
}

// FetchRaw shares Fetch's plain-http rule: a name that does not resolve to a
// loopback address is refused before a request, and no proxy is asked.
func TestFetchRawPlainHTTPStaysOnThisMachine(t *testing.T) {
	proxy, plain, connect := recordingProxy(t)
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("http_proxy", proxy.URL)
	replaceLookup(t, map[string]string{"cfg.localhost": "192.0.2.7"})
	_, err := (&Client{}).FetchRaw(context.Background(), "http://cfg.localhost:9", "a", "b", testKey, FormatJSON)
	var un *Unavailable
	if !errors.As(err, &un) || !strings.Contains(err.Error(), "does not resolve to a loopback address") {
		t.Fatalf("err = %v", err)
	}
	if plain.Load()+connect.Load() != 0 {
		t.Fatal("the request went to the proxy")
	}
}
