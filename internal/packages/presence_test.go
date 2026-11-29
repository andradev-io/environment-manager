package packages

import (
	"errors"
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
	pr := newPresenceWith(win, []string{`Path=Z:\tools;z:\tools;Y:\bin;D:\tools`}, ffs.Stat, fd.drive)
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
		})
	if _, ok := pr.Find("jq", []string{"jq"}); !ok {
		t.Fatal("jq not found")
	}
}
