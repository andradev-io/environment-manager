package packages

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/platform"
)

// fakeDrives answers drive types: Z: is a mapped share, Y: cannot be read,
// every other letter is a local disk. It counts the questions.
type fakeDrives struct{ asked map[byte]int }

func (f *fakeDrives) drive(l byte) (platform.DriveInfo, error) {
	f.asked[l]++
	switch l {
	case 'Z':
		return platform.DriveInfo{Device: `\Device\LanmanRedirector\;Z:0000000000012345\server\share`, Type: platform.DriveRemote}, nil
	case 'Y':
		return platform.DriveInfo{}, errors.New("cannot read")
	}
	return platform.DriveInfo{Device: `\Device\HarddiskVolume3`, Global: `\Device\HarddiskVolume3`, Type: platform.DriveFixed}, nil
}

// S3: a drive the system reports as remote (or whose type cannot be read)
// is refused before any file on it is looked at.
func TestPresenceRefusesRemoteDrives(t *testing.T) {
	ffs := newFakeFS(`Z:\tools\jq.exe`, `z:\tools\rg.exe`, `Y:\bin\jq.exe`, `D:\tools\jq.exe`)
	fd := &fakeDrives{asked: map[byte]int{}}
	win := platform.Machine{OS: "windows", Arch: "amd64"}
	pr := newPresenceWith(win, []string{`Path=Z:\tools;z:\tools;Y:\bin;D:\tools`}, ffs.Stat, fd.drive, nil)
	if p, ok := pr.Find("jq", []string{"jq"}); !ok || p != `D:\tools\jq.exe` {
		t.Fatalf("jq = %q %v", p, ok)
	}
	if p, ok := pr.Find("rg", []string{"rg"}); ok {
		t.Fatalf("rg found on a share at %s", p)
	}
	for _, l := range ffs.paths() {
		if u := strings.ToUpper(l); strings.HasPrefix(u, `Z:`) || strings.HasPrefix(u, `Y:`) {
			t.Errorf("looked at %s", l)
		}
	}
	for l, n := range fd.asked {
		if n != 1 {
			t.Errorf("drive %c: asked %d times", l, n)
		}
	}
	if fd.asked['Z'] != 1 || fd.asked['D'] != 1 {
		t.Errorf("asked %v", fd.asked)
	}
}

// Off Windows a described Windows machine has no drives to ask: only the
// path rules apply. On Windows the real drive types are asked (the system
// drive is local).
func TestPresenceDriveSourceFollowsTheHost(t *testing.T) {
	ffs := newFakeFS(`C:\Tools\jq.exe`)
	win := platform.Machine{OS: "windows", Arch: "amd64"}
	pr := newPresence(win, []string{`Path=C:\Tools`}, ffs.Stat)
	if p, ok := pr.Find("jq", []string{"jq"}); !ok || p != `C:\Tools\jq.exe` {
		t.Fatalf("jq = %q %v (host %s)", p, ok, runtime.GOOS)
	}
	// A Linux machine never asks for drives.
	pr = newPresenceWith(ubuntu, []string{"PATH=/usr/bin"}, newFakeFS("/usr/bin/jq").Stat,
		func(byte) (platform.DriveInfo, error) {
			t.Fatal("drive asked on linux")
			return platform.DriveInfo{}, nil
		}, nil)
	if _, ok := pr.Find("jq", []string{"jq"}); !ok {
		t.Fatal("jq not found")
	}
}

// linkFS is a fake file system with symbolic links: Lstat and Readlink do
// not follow them, Stat follows them (absolute targets, or relative to the
// link's folder, joined lexically). It records every path it is given.
type linkFS struct {
	sep    string
	files  map[string]bool   // executables
	links  map[string]string // link -> target
	looked []string
}

func newLinkFS(sep string) *linkFS {
	return &linkFS{sep: sep, files: map[string]bool{}, links: map[string]string{}}
}

func (f *linkFS) isDir(p string) bool {
	for k := range f.files {
		if strings.HasPrefix(k, p+f.sep) {
			return true
		}
	}
	for k := range f.links {
		if strings.HasPrefix(k, p+f.sep) {
			return true
		}
	}
	return false
}

func (f *linkFS) Lstat(p string) (fs.FileInfo, error) {
	f.looked = append(f.looked, "lstat "+p)
	switch {
	case f.links[p] != "":
		return fakeInfo{name: p, mode: fs.ModeSymlink | 0o777}, nil
	case f.files[p]:
		return fakeInfo{name: p, mode: 0o755}, nil
	case f.isDir(p):
		return fakeInfo{name: p, mode: fs.ModeDir | 0o755}, nil
	}
	return nil, &fs.PathError{Op: "lstat", Path: p, Err: fs.ErrNotExist}
}

func (f *linkFS) Readlink(p string) (string, error) {
	f.looked = append(f.looked, "readlink "+p)
	if t := f.links[p]; t != "" {
		return t, nil
	}
	return "", &fs.PathError{Op: "readlink", Path: p, Err: errors.New("not a link")}
}

func (f *linkFS) follow(p string, depth int) string {
	if depth > 10 {
		return p
	}
	for prefix := range f.links {
		if p == prefix || strings.HasPrefix(p, prefix+f.sep) {
			t := f.links[prefix]
			if !(strings.HasPrefix(t, f.sep) || (len(t) > 1 && t[1] == ':')) {
				t = prefix[:strings.LastIndex(prefix, f.sep)] + f.sep + t
			}
			return f.follow(t+p[len(prefix):], depth+1)
		}
	}
	return p
}

func (f *linkFS) Stat(p string) (fs.FileInfo, error) {
	f.looked = append(f.looked, "stat "+p)
	if q := f.follow(p, 0); f.files[q] {
		return fakeInfo{name: q, mode: 0o755}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
}

// The tester's repro: in WSL a link on PATH to a Windows program
// (/mnt/c/Windows/System32/whoami.exe) does not count as present, and the
// drive mount is never looked at.
func TestPresenceWSLResolvesLinksBeforeLooking(t *testing.T) {
	wsl := ubuntu
	wsl.WSL = true
	lfs := newLinkFS("/")
	lfs.files["/mnt/c/Windows/System32/whoami.exe"] = true
	lfs.files["/run/desktop/mnt/host/c/tools/jq"] = true
	lfs.files["/usr/lib/real/rg"] = true
	lfs.links["/home/ana/bin/whoami.exe"] = "/mnt/c/Windows/System32/whoami.exe"
	lfs.links["/home/ana/bin/whoami"] = "../../../mnt/c/Windows/System32/whoami.exe"
	lfs.links["/home/ana/bin/jq"] = "/run/desktop/mnt/host/c/tools/jq"
	lfs.links["/home/ana/bin/fd"] = "/proc/self/root/mnt/c/fd"
	lfs.links["/home/ana/bin/rg"] = "../../../usr/lib/real/rg"
	lfs.links["/home/ana/win"] = "/mnt/c/Windows/System32"
	env := []string{"PATH=/home/ana/bin:/home/ana/win:/run/desktop/mnt/host/c/tools"}
	pr := newPresenceWith(wsl, env, lfs.Stat, nil, lfs)
	for _, b := range []string{"whoami.exe", "whoami", "jq", "fd"} {
		if p, ok := pr.Find(b, []string{b}); ok {
			t.Errorf("%s present at %s", b, p)
		}
	}
	// A link that stays in the Linux file system still counts, at the path
	// found on PATH.
	if p, ok := pr.Find("rg", []string{"rg"}); !ok || p != "/home/ana/bin/rg" {
		t.Errorf("rg = %q %v", p, ok)
	}
	for _, l := range lfs.looked {
		if target := strings.SplitN(l, " ", 2)[1]; platform.WSLForbidden(target) {
			t.Errorf("looked at %s", l)
		}
	}

	// On a Linux host presence reads this machine's links itself.
	if runtime.GOOS == "linux" {
		dir := t.TempDir()
		link := dir + "/whoami.exe"
		if err := os.Symlink("/mnt/c/Windows/System32/whoami.exe", link); err != nil {
			t.Fatal(err)
		}
		pr := newPresence(wsl, []string{"PATH=" + dir}, os.Stat)
		if p, ok := pr.Find("whoami.exe", []string{"whoami.exe"}); ok {
			t.Errorf("real link counted as present: %s", p)
		}
	}
}

// On Windows a local link or junction whose target is a share or a refused
// drive is never followed; one to a local folder is.
func TestPresenceWindowsLinksToSharesAreRefused(t *testing.T) {
	win := platform.Machine{OS: "windows", Arch: "amd64"}
	lfs := newLinkFS(`\`)
	lfs.files[`D:\real\rg.exe`] = true
	lfs.links[`C:\tools\jq.exe`] = `\\server\share\jq.exe`
	lfs.links[`C:\tools\fd.exe`] = `\??\UNC\server\share\fd.exe`
	lfs.links[`C:\share`] = `\\server\share`
	lfs.links[`C:\tools\bat.exe`] = `Z:\bat.exe`
	lfs.links[`C:\tools\rg.exe`] = `D:\real\rg.exe`
	fd := &fakeDrives{asked: map[byte]int{}}
	pr := newPresenceWith(win, []string{`Path=C:\tools;C:\share\bin`}, lfs.Stat, fd.drive, lfs)
	for _, b := range []string{"jq", "fd", "bat", "git"} {
		if p, ok := pr.Find(b, []string{b}); ok {
			t.Errorf("%s present at %s", b, p)
		}
	}
	if p, ok := pr.Find("rg", []string{"rg"}); !ok || p != `C:\tools\rg.exe` {
		t.Errorf("rg = %q %v", p, ok)
	}
	for _, l := range lfs.looked {
		target := strings.SplitN(l, " ", 2)[1]
		if strings.HasPrefix(target, `\\`) || strings.HasPrefix(strings.ToUpper(target), `Z:`) {
			t.Errorf("looked at %s", l)
		}
		// Nothing behind a refused link is stat'ed.
		if strings.HasPrefix(l, "stat ") && (target == `C:\tools\jq.exe` || target == `C:\tools\fd.exe` || target == `C:\tools\bat.exe` || strings.HasPrefix(target, `C:\share`)) {
			t.Errorf("stat through a refused link: %s", l)
		}
	}
}
