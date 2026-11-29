package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

type goldenQuery struct {
	Op    string   `json:"op"`
	Path  string   `json:"path,omitempty"`
	Args  []string `json:"args,omitempty"`
	Env   []string `json:"env,omitempty"`
	Dir   string   `json:"dir,omitempty"`
	Stats []string `json:"stats,omitempty"`
}

// recordQueries runs every query of m once against a runner that answers
// exit 0 with no output, and returns what was started (or, for scoop, which
// files were looked at).
func recordQueries(t *testing.T, m pkgid.Manager) []goldenQuery {
	t.Helper()
	d := driver(t, m)
	var out []goldenQuery
	ops := []string{"installed"}
	if d.PreflightRequired() {
		ops = append(ops, "available")
	}
	for _, op := range ops {
		r := newRunner(t, answer(0, ""))
		if m == pkgid.Choco {
			// choco asks its version first.
			r = newRunner(t, answer(0, "2.2.2\n"), answer(0, ""))
		}
		p := &fakeProbe{t: t}
		q := testQuery(m, r, p)
		if op == "installed" {
			d.Installed(context.Background(), q, infos[m], sources[m])
		} else {
			d.Available(context.Background(), q, infos[m], sources[m])
		}
		if len(r.calls) > 2 {
			t.Fatalf("%s %s: %d programs", m, op, len(r.calls))
		}
		if len(r.calls) == 0 {
			out = append(out, goldenQuery{Op: op, Stats: p.stats})
		}
		for i, s := range r.calls {
			g := goldenQuery{Op: op, Path: s.Path, Args: s.Args, Env: s.Env, Dir: s.Dir}
			if i == len(r.calls)-1 {
				g.Stats = p.stats
			}
			out = append(out, g)
		}
	}
	return out
}

// TestGoldenQueryArgv: the exact argv, environment and directory of every
// query (testdata/queries.golden.json; -update rewrites it).
func TestGoldenQueryArgv(t *testing.T) {
	all := map[string][]goldenQuery{}
	for _, m := range pkgid.All() {
		all[string(m)] = recordQueries(t, m)
	}
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	path := filepath.Join("testdata", "queries.golden.json")
	if *updateGolden {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(data, want) {
		t.Errorf("queries differ from %s:\n%s", path, data)
	}
}

// removalVerb reports an argument that would remove, uninstall or upgrade
// something (section 6). "--no-remove" (apt) and "--no-upgrade" (winget) are
// guards, not verbs.
func removalVerb(m pkgid.Manager, a string) bool {
	switch strings.ToLower(a) {
	case "remove", "uninstall", "upgrade", "purge", "autoremove", "erase", "reinstall",
		"--remove", "--uninstall", "--upgrade", "dist-upgrade", "full-upgrade", "rm":
		return true
	}
	if strings.HasPrefix(a, "-R") || a == "-U" || strings.HasPrefix(a, "-Sy") {
		return true
	}
	// pacman's combined short options (-Rns, -Su): any R or U, or S with u/y.
	if m == pkgid.Pacman && strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") {
		if strings.ContainsAny(a, "RU") || strings.HasPrefix(a, "-S") && strings.ContainsAny(a, "uy") {
			return true
		}
	}
	return false
}

// TestNoRemovalVerbs: no argv any driver builds, install or query, removes,
// uninstalls or upgrades: no driver has such a method, and none of these
// words or flags appears as an argument.
func TestNoRemovalVerbs(t *testing.T) {
	for _, guard := range []string{"--no-remove", "--no-upgrade"} {
		if removalVerb(pkgid.Apt, guard) {
			t.Fatalf("guard %s counted as a verb", guard)
		}
	}
	for _, bad := range []string{"remove", "-R", "-Rns", "upgrade", "-Syu", "uninstall"} {
		if !removalVerb(pkgid.Pacman, bad) {
			t.Fatalf("%s not counted as a verb", bad)
		}
	}
	checked := 0
	for _, m := range pkgid.All() {
		d := driver(t, m)
		for _, nm := range modes {
			c, err := d.Install(infos[m], sources[m], nm.mode)
			if err != nil {
				continue
			}
			for _, a := range append([]string{c.Path}, c.Args...) {
				checked++
				if removalVerb(m, a) {
					t.Errorf("%s %s install: %q in %q", m, nm.name, a, c.Args)
				}
			}
		}
		for _, g := range recordQueries(t, m) {
			for _, a := range g.Args {
				checked++
				if removalVerb(m, a) {
					t.Errorf("%s %s query: %q in %q", m, g.Op, a, g.Args)
				}
			}
		}
	}
	if checked < 200 {
		t.Fatalf("only %d arguments checked", checked)
	}
}
