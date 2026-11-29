package steps

// Regressions of the last fix round (F9 refused clone sources and folders in
// the preview, cosmetic manifest hints). Each failed on the code before the
// fix (ff7fc80).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/setup"
)

// F9: --plan (and the preview) no longer offers to clone a remote-helper
// source, into ENVMGR_HOME, or to register a folder inside ENVMGR_HOME: the
// dotfiles step is blocked with the reason.
func TestDotfilesRefusedBeforePreview(t *testing.T) {
	cases := map[string]struct {
		answers func(f *fixture) map[string]string
		reason  string
	}{
		"remote helper": {func(f *fixture) map[string]string {
			return map[string]string{AnswerDotfilesSource: "fd::17"}
		}, "remote helper"},
		"remote helper with spaces": {func(f *fixture) map[string]string {
			return map[string]string{AnswerDotfilesSource: "  ext::sh -c x"}
		}, "remote helper"},
		"clone into ENVMGR_HOME": {func(f *fixture) map[string]string {
			return map[string]string{AnswerDotfilesSource: "https://example.invalid/dots.git", AnswerDotfilesDir: filepath.Join(f.em, "repo")}
		}, "ENVMGR_HOME"},
		"register inside ENVMGR_HOME": {func(f *fixture) map[string]string {
			dir := filepath.Join(f.em, "profiles")
			writeRepo(t, dir, defaultFiles(), defaultLinks...)
			return map[string]string{AnswerDotfilesSource: dir}
		}, "ENVMGR_HOME"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			ans := c.answers(f)
			for _, mode := range []runMode{planRun, planYesRun} {
				r := f.run(mode, ans, "")
				out := r.stdout + r.stderr
				for _, q := range []string{"Clone and register it?", "Register it?"} {
					if strings.Contains(out, q) {
						t.Errorf("mode %d: the preview still offers %q:\n%s", mode, q, out)
					}
				}
				if e := r.entry(t, setup.IDDotfiles); e.Outcome != setup.NeedsPerson || !strings.Contains(e.Reason+leftoverText(e.Leftovers), c.reason) {
					t.Errorf("mode %d: %s (%s) %+v, want needs a person naming %q\n%s", mode, e.Outcome, e.Reason, e.Leftovers, c.reason, out)
				}
			}
		})
	}
}

// Cosmetic: a JSON mistake in the manifest gets a JSON hint, not "add a links
// section"; a manifest without links keeps that hint.
func TestManifestHintFitsTheError(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	f.register(repo, "")
	manifest := filepath.Join(repo, ".dotfiles.config.json")
	for content, want := range map[string]string{
		"{\n \"links\": [ {\"src\": \"a\" \"dest\": \"~/a\"} ]\n}": "fix the JSON",
		`{"links": []}`: `add a "links" section`,
		`{"links": [{"src": "../x", "dest": "~/a"}]}`: "correct the entry",
	} {
		if err := os.WriteFile(manifest, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		st := f.detect(setup.IDDotfiles, f.newEnv(nil))
		if len(st.Findings) == 0 || !strings.Contains(st.Findings[0].Fix, want) {
			t.Errorf("%s: fix %+v, want %q", content, st.Findings, want)
		}
	}
}
