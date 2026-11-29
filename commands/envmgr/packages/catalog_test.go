package packages

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func builtinSources(t *testing.T) (string, string) {
	t.Helper()
	dir := filepath.Join("..", "..", "..", "internal", "packages", "catalog", "builtin")
	return filepath.Join(dir, "packages"), filepath.Join(dir, "retired.yaml")
}

func TestCatalogBuildIsDeterministic(t *testing.T) {
	w := newWorld(t)
	src, retired := builtinSources(t)
	out := t.TempDir()
	a, b := filepath.Join(out, "a.json"), filepath.Join(out, "b.json")
	args := []string{"--id", "envmgr-builtin", "--revision", "1", "--generated", "2026-11-29T00:00:00Z", "--retired", retired}
	for _, o := range []string{a, b} {
		r := w.run(append([]string{"packages", "catalog", "build", src, "-o", o}, args...)...)
		if r.code != 0 || !strings.Contains(r.stdout, "Wrote") {
			t.Fatalf("build: %d %q", r.code, r.msg())
		}
	}
	da, _ := os.ReadFile(a)
	db, _ := os.ReadFile(b)
	if len(da) == 0 || !bytes.Equal(da, db) {
		t.Fatal("two builds differ")
	}
	// The same input as the embedded index gives its bytes (a CRLF
	// checkout of the committed file is tolerated).
	committed, err := os.ReadFile(filepath.Join(filepath.Dir(src), "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(da, bytes.ReplaceAll(committed, []byte("\r\n"), []byte("\n"))) {
		t.Fatal("build differs from the committed built-in index")
	}
	if names := listDir(t, out); len(names) != 2 {
		t.Fatalf("temporary files left: %v", names)
	}
	// Overwriting keeps the same bytes.
	if r := w.run(append([]string{"packages", "catalog", "build", src, "-o", a}, args...)...); r.code != 0 {
		t.Fatalf("rebuild: %d %q", r.code, r.msg())
	}
}

func TestCatalogBuildRefusals(t *testing.T) {
	w := newWorld(t)
	src, _ := builtinSources(t)
	o := filepath.Join(t.TempDir(), "i.json")
	base := []string{"packages", "catalog", "build", src, "-o", o, "--id", "x", "--revision", "1", "--generated", "2026-11-29T00:00:00Z"}
	for name, args := range map[string][]string{
		"no output":     {"packages", "catalog", "build", src, "--id", "x", "--revision", "1", "--generated", "2026-11-29T00:00:00Z"},
		"no id":         {"packages", "catalog", "build", src, "-o", o, "--revision", "1", "--generated", "2026-11-29T00:00:00Z"},
		"no revision":   {"packages", "catalog", "build", src, "-o", o, "--id", "x", "--generated", "2026-11-29T00:00:00Z"},
		"no generated":  {"packages", "catalog", "build", src, "-o", o, "--id", "x", "--revision", "1"},
		"bad id":        append(append([]string{}, base...), "--id", "Bad Id"),
		"zero revision": append(append([]string{}, base...), "--revision", "0"),
		"text revision": append(append([]string{}, base...), "--revision", "one"),
		"bad time":      append(append([]string{}, base...), "--generated", "yesterday"),
		"bad commit":    append(append([]string{}, base...), "--commit", "XYZ"),
		"no dir":        {"packages", "catalog", "build", "-o", o, "--id", "x", "--revision", "1", "--generated", "2026-11-29T00:00:00Z"},
	} {
		if r := w.run(args...); r.code != 2 {
			t.Errorf("%s: %d %q", name, r.code, r.msg())
		}
	}
	if _, err := os.Stat(o); err == nil {
		t.Fatal("an index was written")
	}
}

func TestCatalogValidate(t *testing.T) {
	w := newWorld(t)
	src, retired := builtinSources(t)
	if r := w.run("packages", "catalog", "validate", src, "--retired", retired); r.code != 0 || !strings.Contains(r.stdout, "valid (31 packages)") {
		t.Fatalf("validate: %d %q %q", r.code, r.msg(), r.stdout)
	}
	bad := t.TempDir()
	writeFile(t, filepath.Join(bad, "rip-grep.yaml"), "schema: 1\nname: rip-grep\ndescription: x\nhomepage: https://example.com\nsources:\n  apt: {id: ripgrep}\n")
	writeFile(t, filepath.Join(bad, "ripgrep.yaml"), "schema: 1\nname: ripgrep\ndescription: x\nhomepage: https://example.com\nsources:\n  apt: {id: rg}\n")
	writeFile(t, filepath.Join(bad, "notes.txt"), "x")
	r := w.run("packages", "catalog", "validate", bad)
	if r.code != 1 || !strings.Contains(r.msg(), "notes.txt") || !strings.Contains(r.msg(), "rip-grep") {
		t.Fatalf("invalid: %d %q", r.code, r.msg())
	}
	if r := w.run("packages", "catalog", "validate", filepath.Join(bad, "missing")); r.code != 1 {
		t.Fatalf("missing dir: %d", r.code)
	}
	// The catalog commands are hidden from help.
	if r := w.run("packages", "--help"); strings.Contains(r.stdout, "catalog ") && strings.Contains(r.stdout, "Validate and build") {
		t.Fatalf("catalog listed in help:\n%s", r.stdout)
	}
}
