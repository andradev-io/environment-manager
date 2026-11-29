package dotfiles

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// volumeOf is the \\?\Volume{...}\ name of the volume p is on, "" when the
// system does not say (a read-only query; nothing is mounted or changed).
func volumeOf(t *testing.T, p string) string {
	t.Helper()
	root, _ := windows.UTF16PtrFromString(filepath.VolumeName(p) + `\`)
	buf := make([]uint16, 64)
	if err := windows.GetVolumeNameForVolumeMountPoint(root, &buf[0], uint32(len(buf))); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf)
}

// networkOnly blocks and records every lookup of a network, NT or device path
// except a local drive or volume device path (\\?\C:\..., \\?\Volume{...}\).
func networkOnly(t *testing.T) *[]string {
	t.Helper()
	var hits []string
	fsGate = func(p string) error {
		if remoteLike(p) && !testLocalDevice(p) {
			hits = append(hits, p)
			return errors.New("test: network lookup blocked")
		}
		return nil
	}
	t.Cleanup(func() { fsGate = nil })
	return &hits
}

// testLocalDevice is the test's own rule: \\?\ or \\.\ then a drive letter
// or Volume{.
func testLocalDevice(p string) bool {
	s := strings.ToLower(filepath.ToSlash(p))
	if !strings.HasPrefix(s, "//?/") && !strings.HasPrefix(s, "//./") {
		return false
	}
	s = s[4:]
	return strings.HasPrefix(s, "volume{") || len(s) >= 2 && s[1] == ':' && s[0] >= 'a' && s[0] <= 'z'
}

// F3: a link to a local device path (\\?\C:\..., \\.\C:\..., an untranslated
// \??\C:\..., \\?\Volume{...}\...) is walked on, so a second link behind it to
// \\host\share is found by name before anything follows it. Before the fix
// the walk stopped at the first link and the second was left to finalPath.
func TestLinkBehindLocalDeviceLinkIsChecked(t *testing.T) {
	w := newWorld(t)
	mid := filepath.Join(w.root, "mid")     // a link to the network
	srcMid := filepath.Join(w.root, "mid2") // the same, reached from the repository
	noDrive := strings.TrimPrefix(mid, filepath.VolumeName(mid))
	links := map[string]string{
		mid:                             `\\127.0.0.1\share`,
		srcMid:                          `\\127.0.0.1\share`,
		filepath.Join(w.home, "dev"):    `\\?\` + mid,
		filepath.Join(w.home, "dot"):    `\\.\` + mid,
		filepath.Join(w.home, "nt"):     `\??\` + mid,
		filepath.Join(w.home, "lower"):  `//?/` + strings.ToLower(filepath.ToSlash(mid)),
		filepath.Join(w.repo, "devsrc"): `\\?\` + srcMid,
	}
	if vol := volumeOf(t, mid); vol != "" {
		links[filepath.Join(w.home, "vol")] = vol + strings.TrimPrefix(noDrive, `\`)
		links[vol+strings.TrimPrefix(noDrive, `\`)] = `\\127.0.0.1\share` // the same link, by its volume name
	}
	fakeLinks(t, links)
	entries := `{"src": ".zshrc", "dest": "~/dev/a"}, {"src": ".zshrc", "dest": "~/dot/b"}, {"src": ".zshrc", "dest": "~/nt/c"},` +
		`{"src": ".zshrc", "dest": "~/lower/d"}, {"src": "devsrc/x", "dest": "~/e"}`
	if _, ok := links[filepath.Join(w.home, "vol")]; ok {
		entries += `, {"src": ".zshrc", "dest": "~/vol/f"}`
	}
	s := w.svc(t, entries)
	hits := networkOnly(t)
	p, err := s.Plan("")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range p.Items {
		if it.State != StateRefused || !strings.Contains(it.Detail, `\\127.0.0.1\share`) {
			t.Errorf("%s -> %s: %s (%s), want refused naming the network link", it.Link.Src, it.Link.Dest, it.State, it.Detail)
		}
	}
	if len(*hits) > 0 {
		t.Errorf("looked up network paths: %q", *hits)
	}
}

// A link to a local device path that leads to a plain folder, ordinary
// junctions, and a link to a volume name stay accepted.
func TestLocalDeviceLinksStayAccepted(t *testing.T) {
	w := newWorld(t)
	real := filepath.Join(w.root, "realdir")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		filepath.Join(w.home, "dev"): `\\?\` + real,
		filepath.Join(w.home, "nt"):  `\??\` + real,
	}
	if vol := volumeOf(t, real); vol != "" {
		links[filepath.Join(w.home, "vol")] = vol + strings.TrimPrefix(strings.TrimPrefix(real, filepath.VolumeName(real)), `\`)
	}
	fakeLinks(t, links)
	hits := networkOnly(t)
	for l := range links {
		if err := remoteLink(filepath.Join(l, "x", "y"), noRemote); err != nil {
			t.Errorf("%s -> %s: %v", l, links[l], err)
		}
	}
	if len(*hits) > 0 {
		t.Errorf("looked up network paths: %q", *hits)
	}

	// a real junction in a destination's parents and in a source
	j := filepath.Join(w.home, "jdir")
	junction(t, j, real)
	write(t, filepath.Join(w.repo, "sub", ".zshrc"), "# zsh")
	junction(t, filepath.Join(w.repo, "jsrc"), filepath.Join(w.repo, "sub"))
	s := w.svc(t, `{"src": ".zshrc", "dest": "~/jdir/a/b"}, {"src": "jsrc/.zshrc", "dest": "~/c"}`)
	fsGate = nil
	p, err := s.Plan("")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range p.Items {
		if it.State != StateMissing {
			t.Errorf("%s -> %s: %s (%s), want missing", it.Link.Src, it.Link.Dest, it.State, it.Detail)
		}
	}
	if it := p.Items[0]; !strings.EqualFold(it.Real, filepath.Join(real, "a", "b")) {
		t.Errorf("real path %s", it.Real)
	}
}

// F1 (copy mode): a junction inside a copied folder is refused (a copy could
// not keep it; opening it copies what it leads to).
func TestCopyRefusesJunctionInsideCopiedFolder(t *testing.T) {
	w := newWorld(t)
	write(t, filepath.Join(w.repo, "nvim", "init.lua"), "-- init")
	junction(t, filepath.Join(w.repo, "nvim", "j"), w.ssh)
	s := w.svc(t, `{"src": "nvim", "dest": "~/.config/nvim"}`)
	check := w.guardedState(t)
	defer check()
	res, err := s.Link(context.Background(), LinkOptions{Copy: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed() != 1 || !strings.Contains(res.Actions[0].Err.Error(), "junction") {
		t.Errorf("not refused: %+v", res.Actions)
	}
	if _, err := os.Lstat(filepath.Join(w.home, ".config", "nvim")); err == nil {
		t.Error("the folder was copied")
	}
}
