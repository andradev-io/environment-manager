package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
)

const hubFile = "version: 1\ngroups:\n  base: [jq, ripgrep]\n"
const originFile = "version: 1\norigin: {ref: \"hub:ana/work\", ownerId: 123}\ngroups:\n  base: [jq, ripgrep]\n"

// reviewRequests are the plans that need a person (section 2).
func reviewRequests(t *testing.T, w *world) map[string]packages.Request {
	hub := filepath.Join(t.TempDir(), "hub.yaml")
	if err := os.WriteFile(hub, []byte(hubFile), 0o600); err != nil {
		t.Fatal(err)
	}
	index, err := os.ReadFile(filepath.Join("..", "catalog", "builtin", "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	cat := filepath.Join(t.TempDir(), "index.json")
	if err := os.WriteFile(cat, index, 0o600); err != nil {
		t.Fatal(err)
	}
	return map[string]packages.Request{
		"hub policy":   {File: hub, Groups: []string{"base"}, Policy: pkgfile.Public, Origin: pkgfile.Origin{Kind: pkgfile.OriginHub, Ref: "hub:ana/work"}},
		"origin key":   w.file(originFile, "base"),
		"--catalog":    {Names: []string{"jq", "ripgrep"}, CatalogPath: cat},
		"content":      {Content: []byte(hubFile), Groups: []string{"base"}, Policy: pkgfile.Public, Origin: pkgfile.Origin{Kind: pkgfile.OriginHub, Ref: "hub:ana/work"}},
		"content+name": {Content: []byte(hubFile), Names: []string{"jq"}, Policy: pkgfile.Public, Origin: pkgfile.Origin{Kind: pkgfile.OriginURL, Ref: "https://example.org/s.yaml"}},
	}
}

// Each row of the section 2 table, enforced by the engine itself.
func TestReviewRules(t *testing.T) {
	probe := debianWorld(t)
	for name, req := range reviewRequests(t, probe) {
		t.Run(name, func(t *testing.T) {
			// --yes: nothing installed, no query either.
			w := debianWorld(t)
			w.m.noPassword = true
			p := w.prepare(req, Options{Unattended: true, Save: true})
			if !p.NeedsReview() || len(p.Steps()) != 0 || len(w.m.queries) != 0 {
				t.Fatalf("review %v steps %q queries %d", p.NeedsReview(), argvs(p), len(w.m.queries))
			}
			rep := w.run(p)
			if rep.ExitCode() != exitcode.NeedsPerson || len(w.m.attachs) != 0 {
				t.Errorf("exit %d ran %q", rep.ExitCode(), attached(w.m))
			}
			for _, it := range rep.Items {
				if it.Outcome != NeedsPerson || !strings.Contains(it.Reason, "review") {
					t.Errorf("%+v", it)
				}
				if req.Content != nil && !strings.HasPrefix(it.Retry, "envmgr setup --from ") {
					t.Errorf("content retry %q", it.Retry)
				}
				if strings.Contains(it.Retry, "packages install") && req.Content != nil {
					t.Errorf("content retry names packages install: %q", it.Retry)
				}
			}
			// --expect-plan: refused, exit 2.
			_, err := w.host.Prepare(context.Background(), w.svc, req, Options{ExpectPlan: strings.Repeat("a", 64)})
			if !errors.Is(err, ErrNeedsReview) || ErrorCode(err) != exitcode.Refused {
				t.Errorf("--expect-plan: %v", err)
			}
			// Remembered groups: refused.
			if len(req.Groups) > 0 {
				_, err = w.host.Prepare(context.Background(), w.svc, req, Options{GroupsRemembered: true})
				if !errors.Is(err, ErrNeedsReview) {
					t.Errorf("remembered groups: %v", err)
				}
			}
			// Attended: prepared and asked; no approval, no remembered groups.
			p = w.prepare(req, Options{Save: true})
			if len(p.Steps()) == 0 {
				t.Fatalf("an attended review has no steps: %+v", p.Items())
			}
			var b strings.Builder
			if err := p.WritePreview(&b); err != nil || !strings.Contains(b.String(), "Review needed") {
				t.Errorf("preview:\n%s", b.String())
			}
			if err := p.RecordApproval(); err != nil {
				t.Error(err)
			}
			w.run(p)
			for _, f := range []string{ApprovalsFile, GroupsFile} {
				if _, err := os.Stat(filepath.Join(w.home, f)); err == nil {
					t.Errorf("%s was written for a run that needs review", f)
				}
			}
		})
	}
}

// After adopt (no origin key, a path the person typed) the file is the
// person's: --yes works.
func TestAdoptedFileIsUnrestricted(t *testing.T) {
	w := debianWorld(t)
	w.m.noPassword = true
	p := w.prepare(w.file(hubFile, "base"), Options{Unattended: true})
	if p.NeedsReview() || len(p.Steps()) != 3 {
		t.Errorf("review %v steps %q", p.NeedsReview(), argvs(p))
	}
}

// secrets install reads no file and only the built-in catalog: its
// --expect-plan works even when someone else's file is the default one.
func TestBuiltinOnlyIgnoresSomeoneElsesFile(t *testing.T) {
	w := debianWorld(t)
	if err := os.WriteFile(filepath.Join(w.home, ".envmgr.packages.yaml"), []byte(originFile), 0o600); err != nil {
		t.Fatal(err)
	}
	req := packages.Request{Names: []string{"jq"}, BuiltinOnly: true, IgnoreFile: true}
	id := w.prepare(req, Options{PlanOnly: true}).ID()
	p := w.prepare(req, Options{ExpectPlan: id})
	if p.NeedsReview() || len(p.Steps()) != 3 {
		t.Errorf("review %v steps %q", p.NeedsReview(), argvs(p))
	}
}
