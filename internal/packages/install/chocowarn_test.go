package install

import (
	"bytes"
	"strings"
	"testing"
)

// Windows PowerShell 5.1 puts the person's Documents module folder in front
// of PSModulePath whatever envmgr sets, so every plan with a choco install
// step says so: in Warnings (--json, the wizard), and in the preview (the
// confirmation, --plan, the Secrets tab lines). A plan without one does not.
func TestChocoPlanWarnsAboutTheModuleFolder(t *testing.T) {
	w := winWorld(t, elevated(winMachine))
	p := w.prepare(w.file("version: 1\ngroups:\n  g:\n    - ripgrep: {via: choco}\n", "g"), Options{PlanOnly: true})
	if !hasChocoStep(p) {
		t.Fatalf("no choco step: %q", argvs(p))
	}
	if n := strings.Count(strings.Join(p.Warnings(), "\n"), chocoModulesWarning); n != 1 {
		t.Fatalf("warning %d times in %q", n, p.Warnings())
	}
	var b bytes.Buffer
	if err := p.WritePreview(&b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "warning: "+chocoModulesWarning) || !strings.Contains(b.String(), `Documents\WindowsPowerShell\Modules`) {
		t.Fatalf("preview:\n%s", b.String())
	}
	// winget only, choco not planned: no warning.
	w2 := winWorld(t, winMachine)
	p2 := w2.prepare(w2.file("version: 1\ngroups:\n  g:\n    - jq: {via: winget}\n", "g"), Options{PlanOnly: true})
	if hasChocoStep(p2) || strings.Contains(strings.Join(p2.Warnings(), "\n"), "choco runs Windows PowerShell") {
		t.Fatalf("winget plan warns: %q steps %q", p2.Warnings(), argvs(p2))
	}
	// choco present already (no install step): no warning.
	w3 := winWorld(t, elevated(winMachine))
	w3.m.installed[key("choco", "ripgrep")] = true
	w3.m.files[`C:\ProgramData\chocolatey\lib\ripgrep`] = true
	p3 := w3.prepare(w3.file("version: 1\ngroups:\n  g:\n    - ripgrep: {via: choco}\n", "g"), Options{PlanOnly: true})
	if hasChocoStep(p3) || strings.Contains(strings.Join(p3.Warnings(), "\n"), "choco runs Windows PowerShell") {
		t.Fatalf("present choco warns: %q", p3.Warnings())
	}
}

func hasChocoStep(p *Prepared) bool {
	for _, s := range p.Steps() {
		if s.Kind == StepInstall && s.Entry.Manager == "choco" {
			return true
		}
	}
	return false
}
