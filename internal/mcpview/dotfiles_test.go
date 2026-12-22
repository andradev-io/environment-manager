package mcpview

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
)

type hdpLink struct {
	Src  string   `json:"src"`
	Dest string   `json:"dest"`
	OS   []string `json:"os,omitempty"`
}

// hdpDotfiles is a temporary envmgr home, user home and repository, with the
// dotfiles service pointed at them (never the real home).
type hdpDotfiles struct {
	env      Env
	userHome string
	repo     string
}

func newHdpDotfiles(t *testing.T) hdpDotfiles {
	t.Helper()
	d := hdpDotfiles{env: Env{Home: t.TempDir()}, userHome: t.TempDir(), repo: t.TempDir()}
	old := dotfilesService
	dotfilesService = func(env Env) dotfiles.Service {
		return dotfiles.Service{
			Store:    dotfiles.Store{Dir: env.Home},
			Home:     d.userHome,
			RealHome: d.userHome,
			Env:      func(string) string { return "" },
		}
	}
	t.Cleanup(func() { dotfilesService = old })
	return d
}

// register writes the registration file directly (no dotfiles writer).
func (d hdpDotfiles) register(t *testing.T, dir string) {
	t.Helper()
	b, err := json.Marshal(map[string]string{"dir": dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.env.Home, "dotfiles.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (d hdpDotfiles) manifest(t *testing.T, links []hdpLink) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"links": links})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.repo, dotfiles.ManifestFile), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (d hdpDotfiles) file(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(d.repo, name), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// hdpStrip removes every "untrusted" object from a decoded JSON value.
func hdpStrip(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			if k == "untrusted" {
				continue
			}
			out[k] = hdpStrip(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = hdpStrip(val)
		}
		return out
	}
	return v
}

// hdpStrings calls fn for every string in a decoded JSON value.
func hdpStrings(v any, fn func(string)) {
	switch x := v.(type) {
	case map[string]any:
		for _, val := range x {
			hdpStrings(val, fn)
		}
	case []any:
		for _, val := range x {
			hdpStrings(val, fn)
		}
	case string:
		fn(x)
	}
}

// hdpCheckUntrusted asserts that no canary appears outside untrusted, and
// that every string is clean (no control or format rune) and capped.
func hdpCheckUntrusted(t *testing.T, label string, out any, canaries ...string) {
	t.Helper()
	var decoded any
	if err := json.Unmarshal([]byte(hdpJSON(t, out)), &decoded); err != nil {
		t.Fatal(err)
	}
	hdpAbsent(t, label+" (outside untrusted)", hdpJSON(t, hdpStrip(decoded)), canaries...)
	hdpStrings(decoded, func(s string) {
		if n := utf8.RuneCountInString(s); n > MaxTextRunes {
			t.Fatalf("%s: string of %d runes: %.40q", label, n, s)
		}
		for _, r := range s {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				t.Fatalf("%s: control or format rune %U in %q", label, r, s)
			}
		}
	})
}

func TestDotfilesStatus(t *testing.T) {
	d := newHdpDotfiles(t)
	d.register(t, d.repo)
	d.file(t, "zshrc")
	d.manifest(t, []hdpLink{
		{Src: "zshrc", Dest: "~/.zshrc"},
		{Src: "nvim", Dest: "~/.config/nvim"},
		{Src: "plan9only", Dest: "~/p9", OS: []string{"plan9"}},
		{Src: "tok", Dest: "$SECRET_TOKEN/x"},
	})
	out, e := DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{})
	if e != nil {
		t.Fatal(e)
	}
	if !out.Registered || out.NextCursor != "" || len(out.Items) != 4 {
		t.Fatalf("out = %+v", out)
	}
	wantStates := []string{"missing", "src-missing", "skipped", "refused"}
	for i, w := range wantStates {
		if out.Items[i].State != w {
			t.Fatalf("item %d state %q, want %q (%+v)", i, out.Items[i].State, w, out.Items[i])
		}
	}
	if u := out.Items[0].Untrusted; u.Src != "zshrc" || u.Dest != "~/.zshrc" {
		t.Fatalf("item 0 untrusted = %+v", u)
	}
	if !strings.Contains(out.Items[3].Untrusted.Detail, "$SECRET_TOKEN") {
		t.Fatalf("refused detail = %q", out.Items[3].Untrusted.Detail)
	}
	s := hdpJSON(t, out)
	hdpAbsent(t, "dotfiles status", s, d.userHome, d.repo, d.env.Home, filepath.ToSlash(d.userHome), filepath.ToSlash(d.repo))
}

// TestDotfilesStatusCanaries: manifest text appears only under untrusted,
// escaped and capped.
func TestDotfilesStatusCanaries(t *testing.T) {
	d := newHdpDotfiles(t)
	d.register(t, d.repo)
	long := strings.Repeat("a", 1000) + "-canary-tail"
	d.manifest(t, []hdpLink{
		{Src: "canary\u202e-" + hdpInjection + "\x1b[31m-src", Dest: "~/canary-\u200bdest " + hdpInjection},
		{Src: long, Dest: "~/long-canary"},
		{Src: "bidi", Dest: "~/\u2066canary\u2069\r\nsecond line"},
		{Src: "skip", Dest: "~/" + hdpCanaryText, OS: []string{"plan9"}},
	})
	out, e := DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{})
	if e != nil {
		t.Fatal(e)
	}
	if len(out.Items) != 4 {
		t.Fatalf("items = %+v", out.Items)
	}
	hdpCheckUntrusted(t, "dotfiles", out, "canary", hdpInjectionKey, hdpCanaryText, "aaaa")
	if got := out.Items[0].Untrusted.Src; strings.ContainsAny(got, "\u202e\x1b") || !strings.Contains(got, hdpInjectionKey) {
		t.Fatalf("src not escaped or lost: %q", got)
	}
	if got := out.Items[1].Untrusted.Src; utf8.RuneCountInString(got) != MaxTextRunes || strings.Contains(got, "tail") {
		t.Fatalf("long src not capped: %d runes", utf8.RuneCountInString(got))
	}
	if got := out.Items[2].Untrusted.Dest; got != "~/canary second line" {
		t.Fatalf("bidi dest = %q", got)
	}
	hdpAbsent(t, "dotfiles canaries", hdpJSON(t, out), d.userHome, d.repo, filepath.ToSlash(d.userHome))
}

func TestDotfilesStatusPagination(t *testing.T) {
	d := newHdpDotfiles(t)
	d.register(t, d.repo)
	var links []hdpLink
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		links = append(links, hdpLink{Src: n, Dest: "~/" + n})
	}
	d.manifest(t, links)
	var got []string
	cursor := ""
	pages := 0
	for {
		out, e := DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{Limit: 3, Cursor: cursor})
		if e != nil {
			t.Fatal(e)
		}
		pages++
		for _, it := range out.Items {
			got = append(got, it.Untrusted.Src)
		}
		if out.NextCursor == "" {
			break
		}
		if pages > 5 {
			t.Fatal("cursor does not end")
		}
		cursor = out.NextCursor
	}
	if pages != 3 || strings.Join(got, "") != "abcdefg" {
		t.Fatalf("pages %d, items %v", pages, got)
	}
	_, e := DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{Cursor: "not-a-cursor"})
	hdpWantCode(t, "bad cursor", e, CodeInvalidArgument)
	_, e = DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{Limit: MaxLimit + 1})
	hdpWantCode(t, "big limit", e, CodeInvalidArgument)
	_, e = DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{Cursor: encodeCursor(8)})
	hdpWantCode(t, "cursor past the end", e, CodeInvalidArgument)
}

func TestDotfilesStatusResultCap(t *testing.T) {
	d := newHdpDotfiles(t)
	d.register(t, d.repo)
	var links []hdpLink
	// 3-byte runes: each entry is about 1.6 KB, so 60 entries need two pages
	// (planning an entry costs tens of milliseconds on Windows).
	const total = 60
	for i := 0; i < total; i++ {
		n := string(rune('a'+i%26)) + strings.Repeat("x", i/26+1) + strings.Repeat("\u8a9e", 300)
		links = append(links, hdpLink{Src: n, Dest: "~/" + n})
	}
	d.manifest(t, links)
	seen, pages := 0, 0
	cursor := ""
	for i := 0; i < 10; i++ {
		pages++
		out, e := DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{Limit: MaxLimit, Cursor: cursor})
		if e != nil {
			t.Fatal(e)
		}
		if n := len(hdpJSON(t, out)); n > MaxResultBytes {
			t.Fatalf("result of %d bytes", n)
		}
		seen += len(out.Items)
		if out.NextCursor == "" {
			break
		}
		cursor = out.NextCursor
	}
	if seen != total || pages < 2 {
		t.Fatalf("saw %d items in %d pages, want %d in at least 2", seen, pages, total)
	}
}

func TestDotfilesStatusNotRegistered(t *testing.T) {
	d := newHdpDotfiles(t)
	out, e := DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{})
	if e != nil {
		t.Fatal(e)
	}
	if out.Registered || len(out.Items) != 0 || !strings.Contains(hdpJSON(t, out), `"items":[]`) {
		t.Fatalf("out = %s", hdpJSON(t, out))
	}
}

func TestDotfilesStatusMissingRepo(t *testing.T) {
	d := newHdpDotfiles(t)
	gone := filepath.Join(t.TempDir(), "gone-"+hdpCanaryText)
	d.register(t, gone)
	_, e := DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{})
	hdpWantCode(t, "missing repo", e, CodeNotFound)
	hdpAbsent(t, "missing repo", hdpJSON(t, e), hdpCanaryText, gone)

	// a repository without a manifest
	d.register(t, d.repo)
	_, e = DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{})
	hdpWantCode(t, "no manifest", e, CodeNotFound)
}

func TestDotfilesStatusRefusedManifestDoesNotEcho(t *testing.T) {
	d := newHdpDotfiles(t)
	d.register(t, d.repo)
	bad := `{"links": [{"src": "x", "dest": "~/x"}, {"src": "y", "dest": "~/x"}], "note": "` + hdpInjection + `"`
	if err := os.WriteFile(filepath.Join(d.repo, dotfiles.ManifestFile), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	_, e := DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{})
	hdpWantCode(t, "invalid json", e, CodeUnavailable)
	hdpAbsent(t, "invalid json", hdpJSON(t, e), hdpInjectionKey, d.repo)

	// valid JSON, refused: one destination inside another
	d.manifest(t, []hdpLink{{Src: "a", Dest: "~/" + hdpCanaryText}, {Src: "b", Dest: "~/" + hdpCanaryText + "/inner"}})
	_, e = DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{})
	hdpWantCode(t, "nested", e, CodeUnavailable)
	hdpAbsent(t, "nested", hdpJSON(t, e), hdpCanaryText, d.repo)

	// duplicate destination: refused by Validate
	d.manifest(t, []hdpLink{{Src: "a", Dest: "~/" + hdpInjection}, {Src: "b", Dest: "~/" + hdpInjection}})
	_, e = DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{})
	hdpWantCode(t, "duplicate", e, CodeUnavailable)
	hdpAbsent(t, "duplicate", hdpJSON(t, e), hdpInjectionKey)
}

func TestDotfilesStatusCorruptRegistration(t *testing.T) {
	d := newHdpDotfiles(t)
	if err := os.WriteFile(filepath.Join(d.env.Home, "dotfiles.json"), []byte(`{"dir": `+hdpInjection), 0o644); err != nil {
		t.Fatal(err)
	}
	_, e := DotfilesStatus(context.Background(), d.env, DotfilesStatusIn{})
	hdpWantCode(t, "corrupt registration", e, CodeUnavailable)
	hdpAbsent(t, "corrupt registration", hdpJSON(t, e), hdpInjectionKey)
}

func TestDotfilesStatusNoHomeAndCancelled(t *testing.T) {
	_, e := DotfilesStatus(context.Background(), Env{}, DotfilesStatusIn{})
	hdpWantCode(t, "no home", e, CodeUnavailable)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e = DotfilesStatus(ctx, Env{Home: t.TempDir()}, DotfilesStatusIn{})
	hdpWantCode(t, "cancelled", e, CodeTimeout)
}
