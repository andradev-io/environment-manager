package gopassinstall_test

import (
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/gopassinstall"
	gt "github.com/andradev-io/environment-manager/internal/packages/gopassinstall/gopasstest"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
)

func TestOffPath(t *testing.T) {
	w := gt.NewWorld(t, gt.Machine(t, "macos-arm64"))
	w.Runner.Installed[gt.Key(pkgid.Brew, "gopass")] = true
	r := prepare(t, w, gopassinstall.Options{Install: install.Options{PlanOnly: true}})
	off := r.OffPath()
	if !strings.Contains(off, "gopass is installed by brew, but not found on this PATH") {
		t.Fatalf("OffPath %q", off)
	}
	if !strings.Contains(joined(r.Lines()), "Note: "+off) {
		t.Error("Lines lack the text")
	}
	if !r.OffPathAfter(gopassinstall.After{}) {
		t.Error("not checked after the run: still off PATH")
	}
	if !r.OffPathAfter(gopassinstall.After{Checked: true, Status: secretcheck.StoreStatus{State: secretcheck.NotInstalled}}) {
		t.Error("still not found")
	}
	if r.OffPathAfter(gopassinstall.After{Checked: true, Status: secretcheck.StoreStatus{State: secretcheck.NoStore}}) {
		t.Error("found after the run, still reported off PATH")
	}

	// gopass on PATH before (any other state): no text.
	w2 := gt.NewWorld(t, gt.Machine(t, "macos-arm64"))
	w2.Runner.Installed[gt.Key(pkgid.Brew, "gopass")] = true
	w2.Before = secretcheck.StoreStatus{State: secretcheck.Ready, Version: "1.17.5"}
	if r2 := prepare(t, w2, gopassinstall.Options{Install: install.Options{PlanOnly: true}}); r2.OffPath() != "" || r2.OffPathAfter(gopassinstall.After{}) {
		t.Errorf("found gopass reported off PATH: %q", r2.OffPath())
	}
	// gopass to be installed: no text.
	w3 := gt.NewWorld(t, gt.Machine(t, "macos-arm64"))
	if r3 := prepare(t, w3, gopassinstall.Options{Install: install.Options{PlanOnly: true}}); r3.OffPath() != "" {
		t.Errorf("missing gopass reported off PATH: %q", r3.OffPath())
	}
}
