package platform

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

func link(target string) fakeNode { return fakeNode{mode: fs.ModeSymlink | 0o777, link: target} }

// noForbiddenCall fails when the fake was asked anything about a path under
// a drive mount or /proc.
func noForbiddenCall(t *testing.T, what string, p *fakeProbe) {
	t.Helper()
	for _, c := range p.calls {
		if target := strings.SplitN(c, " ", 2)[1]; wslForbidden(target) || cleanedUnderMount(target) {
			t.Errorf("%s: probed %q", what, c)
		}
	}
}

// In WSL a manager program is resolved link by link before it is judged:
// one that leads into a drive mount or through /proc is refused, and the
// resolution itself never touches those paths.
func TestWSLRefusesLinksIntoDriveMountsAndProc(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]fakeNode
		env   []string
	}{
		{"absolute link to a drive mount", map[string]fakeNode{"/usr/local/bin/brew": link("/mnt/c/tools/brew")}, []string{"PATH=/usr/local/bin"}},
		{"relative link to a drive mount", map[string]fakeNode{"/usr/local/bin/brew": link("../../../mnt/c/tools/brew")}, []string{"PATH=/usr/local/bin"}},
		{"unclean link text", map[string]fakeNode{"/usr/local/bin/brew": link("//mnt/./c/tools/brew")}, []string{"PATH=/usr/local/bin"}},
		{"a PATH folder that is a link", map[string]fakeNode{"/home/ana/bin": link("/mnt/d/bin")}, []string{"PATH=/home/ana/bin"}},
		{"a chain of links", map[string]fakeNode{"/home/ana/bin": link("/opt/x"), "/opt/x": link("y"), "/opt/y": link("/mnt/c/bin")}, []string{"PATH=/home/ana/bin"}},
		{"through /proc/self/root", map[string]fakeNode{"/usr/local/bin/brew": link("/proc/self/root/mnt/c/brew")}, []string{"PATH=/usr/local/bin"}},
		{"through /proc/1/root", map[string]fakeNode{"/usr/local/bin/brew": link("/proc/1/root/usr/bin/brew")}, []string{"PATH=/usr/local/bin"}},
		{"/proc on PATH", nil, []string{"PATH=/proc/self/root/usr/local/bin"}},
		{"HOME is a link to a drive mount", map[string]fakeNode{"/home/ana": link("/mnt/c/Users/ana")}, []string{"HOME=/home/ana"}},
		{"the known brew location is a link", map[string]fakeNode{"/home/linuxbrew": link("/mnt/c/linuxbrew")}, nil},
	}
	for _, c := range cases {
		p := newFakeProbe("linux")
		p.addFile("/mnt/c/tools/brew", fakeNode{mode: 0o755})
		p.addFile("/mnt/c/bin/brew", fakeNode{mode: 0o755})
		p.addFile("/mnt/d/bin/brew", fakeNode{mode: 0o755})
		p.addFile("/mnt/c/Users/ana/.nix-profile/bin/nix", fakeNode{mode: 0o755})
		p.addFile("/mnt/c/linuxbrew/.linuxbrew/bin/brew", fakeNode{mode: 0o755})
		p.addFile("/proc/self/root/usr/local/bin/brew", fakeNode{mode: 0o755})
		for path, n := range c.files {
			p.addFile(path, n)
		}
		got := DetectManagers(wslUbuntu(), c.env, p)
		for _, mgr := range []pkgid.Manager{pkgid.Brew, pkgid.Nix} {
			if i := find(got, mgr); i.Usable {
				t.Errorf("%s: %s usable at %s", c.name, mgr, i.Path)
			}
		}
		noForbiddenCall(t, c.name, p)
	}
}

// Links that stay inside the Linux file system are followed as before, and
// the reported path is the one found (not the resolved one).
func TestWSLFollowsOrdinaryLinks(t *testing.T) {
	p := newFakeProbe("linux")
	p.addFile("/home/linuxbrew/.linuxbrew/Homebrew/bin/brew", fakeNode{mode: 0o755})
	p.addFile("/home/linuxbrew/.linuxbrew/bin/brew", link("../Homebrew/bin/brew"))
	p.addFile("/usr/local/bin/nix", link("/nix/var/nix/profiles/default/bin/nix"))
	p.addFile("/nix/var/nix/profiles/default", link("/nix/store/abc-profile"))
	p.addFile("/nix/store/abc-profile/bin/nix", fakeNode{mode: 0o755})
	got := DetectManagers(wslUbuntu(), []string{"PATH=/usr/local/bin"}, p)
	if i := find(got, pkgid.Brew); !i.Usable || i.Path != "/home/linuxbrew/.linuxbrew/bin/brew" {
		t.Errorf("brew: %+v", i)
	}
	if i := find(got, pkgid.Nix); !i.Usable || i.Path != "/nix/var/nix/profiles/default/bin/nix" {
		t.Errorf("nix: %+v", i)
	}
}

func TestWSLResolver(t *testing.T) {
	p := newFakeProbe("linux")
	p.addFile("/a/b/file", fakeNode{mode: 0o644})
	p.addFile("/a/l1", link("b"))
	p.addFile("/a/up", link("../a/b/file"))
	p.addFile("/loop1", link("/loop2"))
	p.addFile("/loop2", link("loop1"))
	p.addFile("/a/empty", link(""))
	p.addFile("/a/b/x", link("../../proc/self/cwd"))
	r := newWSLResolver(p)
	for in, want := range map[string]string{
		"/a/b/file":         "/a/b/file",
		"/a/l1/file":        "/a/b/file",
		"/a/up":             "/a/b/file",
		"/a/./l1/../b/file": "/a/b/file",
		"//a//b/file":       "/a/b/file",
	} {
		if got, err := r.resolve(in); err != nil || got != want {
			t.Errorf("resolve(%s) = %q, %v; want %s", in, got, err, want)
		}
	}
	for in, want := range map[string]error{
		"/loop1":         errTooManyLinks,
		"/a/empty":       fs.ErrNotExist,
		"/a/b/x":         errRefused,
		"/a/b/file/more": errNotDir,
		"/missing/x":     fs.ErrNotExist,
		"/mnt/c":         errRefused,
		"/proc":          errRefused,
		"relative":       errRefused,
	} {
		if _, err := r.resolve(in); !errors.Is(err, want) {
			t.Errorf("resolve(%s): %v, want %v", in, err, want)
		}
	}
	noForbiddenCall(t, "resolver", p)

	// Without a LinkProbe nothing can be judged, so nothing is used.
	if _, err := newWSLResolver(minimalProbe{p}).resolve("/a/b/file"); !errors.Is(err, errNoLinkProbe) {
		t.Errorf("no link probe: %v", err)
	}
	p = newFakeProbe("linux")
	p.addFile("/usr/bin/apt-get", fakeNode{mode: 0o755})
	p.addFile("/home/linuxbrew/.linuxbrew/bin/brew", fakeNode{mode: 0o755})
	for _, i := range DetectManagers(wslUbuntu(), nil, minimalProbe{p}) {
		if i.Usable {
			t.Errorf("usable in WSL without links: %+v", i)
		}
	}
}

func TestWSLForbidden(t *testing.T) {
	for p, want := range map[string]bool{
		"/mnt/c": true, "/mnt/c/x": true, "//mnt/./c": true, "/mnt/wsl": false, "/mnt": false,
		"/proc": true, "/proc/self/root": true, "/proc/1/root/x": true, "/./proc/x": true, "/procx": false,
		"/usr/bin": false,
	} {
		if got := wslForbidden(p); got != want {
			t.Errorf("wslForbidden(%s) = %v", p, got)
		}
	}
}
