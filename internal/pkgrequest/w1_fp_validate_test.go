package pkgrequest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Follow-up fp of work package F-1: the plan item sources and the exact size
// bound of ValidateReport.

// A plan item names no source, or a whole one (a manager of Managers, a
// package id valid for it, a bucket only on a scoop item), on a decided item
// (present, needs_person, failed, skipped) as on an install item; the sudo
// flags are for install items only, both or neither.
func TestValidateReportItemSources(t *testing.T) {
	accepted := map[string]PlanItem{
		"present, found by its manager": {Name: "git", Status: StatusPresent, Manager: "apt", ID: "git"},
		"present, by its binary":        {Name: "tmux", Status: StatusPresent},
		"choco needs a person":          {Name: "7zip", Status: StatusNeedsPerson, Manager: "choco", ID: "7zip"},
		"failed with its source":        {Name: "curl", Status: StatusFailed, Manager: "apt", ID: "curl"},
		"failed, no source":             {Name: "notapkg", Status: StatusFailed},
		"skipped":                       {Name: "zsh", Status: StatusSkipped},
		"skipped with its source":       {Name: "zsh", Status: StatusSkipped, Manager: "brew", ID: "zsh"},
		"a present scoop item":          {Name: "fd", Status: StatusPresent, Manager: "scoop", ID: "fd", Bucket: "main"},
		"a scoop item for a person":     {Name: "fd", Status: StatusNeedsPerson, Manager: "scoop", ID: "fd", Bucket: "extras"},
		"a scoop item without a bucket": {Name: "fd", Status: StatusFailed, Manager: "scoop", ID: "fd"},
		"a scoop install":               {Name: "fd", Status: StatusInstall, Manager: "scoop", ID: "fd", Bucket: "main"},
		"a brew-cask install":           {Name: "firefox", Status: StatusInstall, Manager: "brew-cask", ID: "firefox"},
		"a winget install":              {Name: "git", Status: StatusInstall, Manager: "winget", ID: "Git.Git"},
		"an apt install through sudo":   {Name: "git", Status: StatusInstall, Manager: "apt", ID: "git", Elevated: true, Sudo: true},
		"a flatpak id":                  {Name: "app", Status: StatusPresent, Manager: "flatpak", ID: "org.example.App"},
	}
	for name, it := range accepted {
		if err := ValidateReport(withPlanItem(it), nil); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	refused := map[string]struct {
		it   PlanItem
		says string
	}{
		"a manager without its id":       {PlanItem{Name: "git", Status: StatusPresent, Manager: "apt"}, "plan.items[0] names a manager, so it needs its package id"},
		"an id without a manager":        {PlanItem{Name: "git", Status: StatusPresent, ID: "git"}, "plan.items[0].id needs a manager"},
		"a bucket without a manager":     {PlanItem{Name: "fd", Status: StatusFailed, Bucket: "main"}, "plan.items[0].bucket is for scoop items only"},
		"a bucket and an id, no manager": {PlanItem{Name: "fd", Status: StatusFailed, ID: "fd", Bucket: "main"}, "plan.items[0].id needs a manager"},
		"a bucket on a decided apt item": {PlanItem{Name: "git", Status: StatusNeedsPerson, Manager: "apt", ID: "git", Bucket: "main"}, "plan.items[0].bucket is for scoop items only"},
		"a bucket on a winget install":   {PlanItem{Name: "git", Status: StatusInstall, Manager: "winget", ID: "Git.Git", Bucket: "main"}, "plan.items[0].bucket is for scoop items only"},
		"a bad scoop bucket":             {PlanItem{Name: "fd", Status: StatusPresent, Manager: "scoop", ID: "fd", Bucket: "con"}, "plan.items[0].bucket is not a valid scoop bucket"},
		"a scoop bucket without an id":   {PlanItem{Name: "fd", Status: StatusPresent, Manager: "scoop", Bucket: "main"}, "plan.items[0] names a manager, so it needs its package id"},
		"a decided item's bad id":        {PlanItem{Name: "git", Status: StatusFailed, Manager: "apt", ID: "-rf"}, "plan.items[0].id is not a valid apt package id"},
		"a flag as a choco id":           {PlanItem{Name: "git", Status: StatusNeedsPerson, Manager: "choco", ID: "-y"}, "plan.items[0].id is not a valid choco package id"},
		"a decided item's manager":       {PlanItem{Name: "git", Status: StatusSkipped, Manager: "zypper", ID: "git"}, "plan.items[0].manager is not a known package manager"},
		"an install without a source":    {PlanItem{Name: "git", Status: StatusInstall}, "plan.items[0] is installed by a step"},
		"sudo without elevated":          {PlanItem{Name: "git", Status: StatusInstall, Manager: "apt", ID: "git", Sudo: true}, "elevated and sudo cannot differ"},
		"elevated without sudo":          {PlanItem{Name: "git", Status: StatusInstall, Manager: "apt", ID: "git", Elevated: true}, "elevated and sudo cannot differ"},
		"sudo on a present item":         {PlanItem{Name: "git", Status: StatusPresent, Manager: "apt", ID: "git", Elevated: true, Sudo: true}, "has no install step"},
		"elevated on a choco item":       {PlanItem{Name: "7zip", Status: StatusNeedsPerson, Manager: "choco", ID: "7zip", Elevated: true}, "has no install step"},
	}
	for name, c := range refused {
		err := ValidateReport(withPlanItem(c.it), nil)
		wantInvalid(t, name, err)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want it to say %q", name, err, c.says)
		}
	}
}

// The whole report is measured as encoded: exactly MaxReportBytes passes the
// size check (this report is then refused for its over-long reason, a later
// check), one byte more is refused for its size, before anything else.
func TestValidateReportSizeBoundIsExact(t *testing.T) {
	sizeErr := fmt.Sprintf("the report is over %d bytes", MaxReportBytes)
	base := Report{RequestID: testRequestID, Rev: 1, State: StatePlanning}
	b, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	r := base
	r.Reason = strings.Repeat("x", MaxReportBytes-len(b))
	if b, _ := json.Marshal(r); len(b) != MaxReportBytes {
		t.Fatalf("control: the report is %d bytes, want %d", len(b), MaxReportBytes)
	}
	err = ValidateReport(r, nil)
	wantInvalid(t, "exactly the limit", err)
	if err == nil || strings.Contains(err.Error(), sizeErr) || !strings.Contains(err.Error(), "reason is over 256 bytes") {
		t.Fatalf("a report of exactly %d bytes: %v, want the reason's limit, not the size", MaxReportBytes, err)
	}
	r.Reason += "x"
	err = ValidateReport(r, nil)
	wantInvalid(t, "one byte over", err)
	if err == nil || !strings.Contains(err.Error(), sizeErr) {
		t.Fatalf("a report of %d bytes: %v, want the size", MaxReportBytes+1, err)
	}
}
