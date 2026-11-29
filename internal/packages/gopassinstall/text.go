package gopassinstall

import (
	"bytes"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
)

// SetupDocs is gopass's own setup guide (the catalog's manual URL and
// .claude/docs/spike-gopass.md).
const SetupDocs = "https://www.gopass.pw/docs/setup"

// debianText is shown, never run, when gopass cannot be installed on the
// Debian family (no nix or brew here). It names only what the spike
// documents: gopass's own APT repository (packages.gopass.pw, the packages
// gopass and gopass-archive-keyring) or a release .deb.
var debianText = []string{
	"gopass on Debian, Ubuntu and their derivatives (envmgr runs none of this):",
	"  The distro package named gopass is an unrelated tool, so envmgr never installs gopass with apt, and it adds no repository.",
	"  Install gopass yourself as " + SetupDocs + " describes: from gopass's own APT repository (packages.gopass.pw: the packages gopass and gopass-archive-keyring), or from the .deb file of a gopass release.",
	"  Then check it with: envmgr secrets status",
}

// manualLines are the instructions for every part envmgr does not run
// (decided as needing a person), plus the Debian text when gopass is one of
// them on the Debian family.
func manualLines(p *install.Prepared) (out, extra []string) {
	gopassManual := false
	for _, it := range p.Items() {
		if it.Outcome != install.NeedsPerson {
			continue
		}
		line := it.Name
		if it.Manager != "" {
			line += " (" + string(it.Manager) + ")"
		}
		if it.Reason != "" {
			line += ": " + it.Reason
		}
		out = append(out, packages.Safe(line))
		if it.Command != "" {
			out = append(out, "    "+packages.Safe(it.Command))
		}
		if it.Name == Gopass {
			gopassManual = true
		}
	}
	pl := p.Plan()
	if gopassManual && DebianFamily(pl.Machine) && gopassNotPlanned(pl) {
		extra = append(extra, debianText...)
	}
	return append(out, extra...), extra
}

// gopassNotPlanned: the plan has no install source for gopass here (manual
// or blocked), as opposed to a source the engine would not run.
func gopassNotPlanned(pl plan.Plan) bool {
	for _, e := range pl.Entries {
		if e.Name == Gopass {
			return e.Status == plan.Manual || e.Status == plan.Blocked
		}
	}
	return false
}

// Lines are the whole plan as text, for a confirmation or the Secrets tab:
// the engine's preview (warnings, the steps in the order they run with the
// elevated ones first, then the parts that need a person, failed, present
// or skipped), envmgr's notes, and the manual instructions. Safe for a
// terminal; the tab filters them again.
func (r *Result) Lines() []string {
	var b bytes.Buffer
	_ = r.Prepared.WritePreview(&b)
	out := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	for _, n := range r.Notes {
		out = append(out, "Note: "+n)
	}
	if off := r.OffPath(); off != "" {
		out = append(out, "Note: "+off+" (`"+StatusCommand+"`).")
	}
	// The parts that need a person are in the preview already; only the
	// longer setup text is added.
	return append(out, r.extra...)
}
