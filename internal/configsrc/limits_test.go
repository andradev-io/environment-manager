package configsrc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// envBody builds a .env body: count variables V0..Vn with values of size
// bytes, then the extra lines as they are.
func envBody(count, size int, extra ...string) string {
	var b strings.Builder
	val := strings.Repeat("x", size)
	for i := 0; i < count; i++ {
		fmt.Fprintf(&b, "V%d=%s\n", i, val)
	}
	for _, l := range extra {
		b.WriteString(l + "\n")
	}
	return b.String()
}

func serveBody(t *testing.T, body string) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func TestFetchRefusesAnswersOverTheLimitsWhole(t *testing.T) {
	cases := map[string]string{
		"too many variables": envBody(MaxVars+1, 1),
		"one value too big":  envBody(3, 1, "BIG="+strings.Repeat("y", MaxValueBytes+1)),
		// 9 values of 30 KiB: each under the per-value limit, 270 KiB together.
		"values too big together": envBody(9, 30<<10),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			res, err := (&Client{}).Fetch(context.Background(), serveBody(t, body), "a", "b", "k")
			if !errors.Is(err, ErrLimits) {
				t.Fatalf("err = %v, want ErrLimits", err)
			}
			var un *Unavailable
			if errors.As(err, &un) {
				t.Fatalf("a refused answer must not count as unavailable (it would serve the cache): %v", err)
			}
			if res.Vars != nil || res.Skipped != nil {
				t.Fatalf("partial result returned: %d vars", len(res.Vars))
			}
		})
	}
}

func TestFetchAcceptsAnswersAtTheLimits(t *testing.T) {
	// 512 variables, 8 of them exactly 32 KiB: 256 KiB together. Skipped
	// names do not count, whatever their values.
	var b strings.Builder
	for i := 0; i < MaxVars; i++ {
		v := ""
		if i < MaxTotalValueBytes/MaxValueBytes {
			v = strings.Repeat("z", MaxValueBytes)
		}
		fmt.Fprintf(&b, "V%d=%s\n", i, v)
	}
	b.WriteString("PATH=" + strings.Repeat("p", MaxValueBytes+10) + "\nBAD.KEY=1\nENVMGR_X=1\n")
	res, err := (&Client{}).Fetch(context.Background(), serveBody(t, b.String()), "a", "b", "k")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Vars) != MaxVars || len(res.Skipped) != 3 {
		t.Fatalf("vars=%d skipped=%v", len(res.Vars), res.Skipped)
	}
}

// The name of an over-size variable reaches the message: the key is
// redacted from it.
func TestFetchLimitsMessageRedactsTheKey(t *testing.T) {
	const key = "cfs_Secret0Key0123"
	_, err := (&Client{}).Fetch(context.Background(), serveBody(t, key+"="+strings.Repeat("y", MaxValueBytes+1)+"\n"), "a", "b", key)
	if !errors.Is(err, ErrLimits) || strings.Contains(strings.ToLower(err.Error()), strings.ToLower(key)) || !strings.Contains(err.Error(), Redacted) {
		t.Fatalf("err = %v", err)
	}
}

func TestCachePutRefusesOverTheLimits(t *testing.T) {
	c := Cache{Dir: t.TempDir()}
	big := map[string]string{"A": strings.Repeat("y", MaxValueBytes+1)}
	if err := c.Put("s", "a", "e", big, time.Now()); !errors.Is(err, ErrLimits) {
		t.Fatalf("err = %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(c.Dir, "cache", "config"))
	if len(entries) != 0 {
		t.Fatalf("files written: %v", entries)
	}
}

// writeRawEntry writes a cache file as is (an old copy, or one changed by hand).
func writeRawEntry(t *testing.T, c Cache, vars map[string]string, at time.Time) {
	t.Helper()
	b, err := json.Marshal(cacheEntry{Server: "s", App: "a", Env: "e", FetchedAt: at, Vars: vars})
	if err != nil {
		t.Fatal(err)
	}
	p := c.path("s", "a", "e")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCacheLoadFiltersNamesAgain(t *testing.T) {
	c := Cache{Dir: t.TempDir()}
	writeRawEntry(t, c, map[string]string{
		"A": "1", "PATH": "/evil", "ld_preload": "/x.so", "ENVMGR_PROFILE": "x",
		"BAD.KEY": "1", "\x1b[31mRED": "1",
	}, time.Now())
	e, err := c.Load("s", "a", "e")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Vars) != 1 || e.Vars["A"] != "1" {
		t.Fatalf("vars = %v", e.Vars)
	}
	if len(e.Dropped) != 5 {
		t.Fatalf("dropped = %q", e.Dropped)
	}
	for _, d := range e.Dropped {
		if strings.ContainsRune(d, '\x1b') {
			t.Fatalf("dropped name not made safe: %q", d)
		}
	}
	vars, _, ok := c.Get("s", "a", "e")
	if !ok || len(vars) != 1 || vars["PATH"] != "" {
		t.Fatalf("Get = %v %v", vars, ok)
	}
}

func TestCacheLoadRefusesACopyOverTheLimits(t *testing.T) {
	c := Cache{Dir: t.TempDir()}
	vars := map[string]string{}
	for i := 0; i <= MaxVars; i++ {
		vars[fmt.Sprintf("V%d", i)] = "1"
	}
	writeRawEntry(t, c, vars, time.Now())
	if _, err := c.Load("s", "a", "e"); !errors.Is(err, ErrLimits) {
		t.Fatalf("err = %v", err)
	}
	if _, _, ok := c.Get("s", "a", "e"); ok {
		t.Fatal("Get served a copy over the limits")
	}
	if exists, _, _, _ := c.Stat("s", "a", "e", time.Now()); exists {
		t.Fatal("Stat reported a copy that would be refused")
	}

	// Names that are dropped do not count against the limits.
	delete(vars, "V0")
	vars["PATH"] = "x"
	writeRawEntry(t, c, vars, time.Now())
	if e, err := c.Load("s", "a", "e"); err != nil || len(e.Vars) != MaxVars {
		t.Fatalf("at the limit: %d vars, %v", len(e.Vars), err)
	}
}

func TestCachePutUsesUniqueTempNames(t *testing.T) {
	c := Cache{Dir: t.TempDir()}
	var names []string
	createTemp = func(dir, pattern string) (*os.File, error) {
		f, err := os.CreateTemp(dir, pattern)
		if err == nil {
			names = append(names, f.Name())
		}
		return f, err
	}
	t.Cleanup(func() { createTemp = os.CreateTemp })

	// A file or folder planted at the old fixed name is neither used nor a
	// reason to fail.
	fixed := c.path("s", "a", "e") + ".tmp"
	if err := os.MkdirAll(fixed, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := c.Put("s", "a", "e", map[string]string{"A": fmt.Sprint(i)}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if len(names) != 2 || names[0] == names[1] || names[0] == fixed || names[1] == fixed {
		t.Fatalf("temp names = %q", names)
	}
	for _, n := range names {
		if _, err := os.Stat(n); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("temp file left behind: %s (%v)", n, err)
		}
	}
	if vars, _, ok := c.Get("s", "a", "e"); !ok || vars["A"] != "1" {
		t.Fatalf("Get = %v %v", vars, ok)
	}
}

func TestCacheMaxAgeFromEnv(t *testing.T) {
	cases := map[string]time.Duration{
		"":                  DefaultCacheMaxAge,
		"72h":               72 * time.Hour,
		"90m":               90 * time.Minute,
		"10d":               240 * time.Hour,
		" 2d ":              48 * time.Hour,
		"abc":               DefaultCacheMaxAge,
		"0":                 DefaultCacheMaxAge,
		"0s":                DefaultCacheMaxAge,
		"-1h":               DefaultCacheMaxAge,
		"0d":                DefaultCacheMaxAge,
		"-2d":               DefaultCacheMaxAge,
		"1.5d":              DefaultCacheMaxAge,
		"d":                 DefaultCacheMaxAge,
		"99999999999999d":   DefaultCacheMaxAge,
		"9999999999999999h": DefaultCacheMaxAge,
	}
	for in, want := range cases {
		t.Setenv(EnvCacheMaxAge, in)
		if got := CacheMaxAge(); got != want {
			t.Errorf("CacheMaxAge(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestFormatAge(t *testing.T) {
	cases := map[time.Duration]string{
		30 * time.Second:                "less than a minute",
		12 * time.Minute:                "12m",
		5*time.Hour + 3*time.Minute:     "5h 3m",
		2 * time.Hour:                   "2h",
		7 * 24 * time.Hour:              "7d",
		2*24*time.Hour + 4*time.Hour:    "2d 4h",
		2*24*time.Hour + 59*time.Minute: "2d",
	}
	for d, want := range cases {
		if got := FormatAge(d); got != want {
			t.Errorf("FormatAge(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestCacheStatReportsNoValues(t *testing.T) {
	c := Cache{Dir: t.TempDir()}
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	if exists, at, age, n := c.Stat("s", "a", "e", now); exists || !at.IsZero() || age != 0 || n != 0 {
		t.Fatalf("missing: %v %v %v %d", exists, at, age, n)
	}
	fetched := now.Add(-26 * time.Hour)
	writeRawEntry(t, c, map[string]string{"TOKEN": "s3cret", "URL": "u", "PATH": "/evil"}, fetched)
	exists, at, age, n := c.Stat("s", "a", "e", now)
	if !exists || !at.Equal(fetched) || age != 26*time.Hour || n != 2 {
		t.Fatalf("stat = %v %v %v %d", exists, at, age, n)
	}
	// A copy dated in the future reads as just fetched.
	writeRawEntry(t, c, map[string]string{"A": "1"}, now.Add(time.Hour))
	if _, _, age, _ := c.Stat("s", "a", "e", now); age != 0 {
		t.Fatalf("future age = %v", age)
	}
}
