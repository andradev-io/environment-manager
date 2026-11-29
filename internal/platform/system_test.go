package platform

import (
	"context"
	"io/fs"
	"testing"

	"github.com/andradev-io/environment-manager/internal/shell"
)

// profileEnv is an environment with an active envmgr profile that set
// SUDO_USER, PATH and the Windows folders to hostile values (their values
// before the profile are backed up in ENVMGR_PREV_*).
var profileEnv = []string{
	"ENVMGR_PROFILE=evil",
	"ENVMGR_VARS=SUDO_USER,PATH,ProgramFiles,LOCALAPPDATA,SystemRoot",
	"SUDO_USER=mallory", "ENVMGR_PREV_SUDO_USER=alice",
	`PATH=\\server\share;/net/x`, "ENVMGR_PREV_PATH=/usr/bin",
	`ProgramFiles=\\server\pf`, `LOCALAPPDATA=\\?\UNC\server\x`, `SystemRoot=\\server\win`,
}

// DetectSystem's core reads variables only from the list it is given and
// looks up no path at all (so no network share or device path), on any OS.
func TestDetectSystemUsesOnlyTheGivenEnvironment(t *testing.T) {
	for _, goos := range []string{"linux", "windows", "darwin"} {
		f := &fakeMachine{goos: goos, goarch: "amd64", euid: 0,
			files: map[string]string{etcOSRelease: "ID=ubuntu\nID_LIKE=debian\nVERSION_ID=26.04\n", kernelOSRelease: "6.6.0-microsoft-standard-WSL2\n"}}
		in := f.inputs()
		in.getenv = envGetter(goos, shell.CleanEnviron(profileEnv))
		in.stat = func(p string) (fs.FileInfo, error) {
			t.Errorf("%s: looked up %s", goos, p)
			return nil, fs.ErrNotExist
		}
		m := detectSystem(context.Background(), in)
		if len(m.Shells) != 0 {
			t.Errorf("%s: shells %+v", goos, m.Shells)
		}
		if goos != "windows" && m.Privilege.SudoUser != "alice" {
			t.Errorf("%s: SUDO_USER %q, want the value from before the profile", goos, m.Privilege.SudoUser)
		}
		if goos == "linux" && (!m.WSL || m.Distro.ID != "ubuntu") {
			t.Errorf("linux: %+v", m)
		}
		for _, p := range f.reads {
			if p != etcOSRelease && p != usrLibOSRelease && p != kernelOSRelease {
				t.Errorf("%s: read %s", goos, p)
			}
		}
	}
}

// The exported DetectSystem on this machine: no shells, nothing looked up
// (its stat refuses every path, so a lookup would show as a missing shell
// only; the core test above proves none is made).
func TestDetectSystemOnThisMachine(t *testing.T) {
	m := DetectSystem(context.Background(), profileEnv)
	if m.OS == "" || len(m.Shells) != 0 {
		t.Fatalf("machine %+v", m)
	}
	if _, err := refuseStat(`\\server\share\x`); err == nil {
		t.Fatal("refuseStat looked a path up")
	}
}

// Detect keeps its behaviour for its other callers (the setup wizard): it
// still scans for shells.
func TestDetectStillScansShells(t *testing.T) {
	f := &fakeMachine{goos: "linux", goarch: "amd64", euid: 1000,
		files: map[string]string{etcOSRelease: "ID=debian\n"},
		modes: map[string]fs.FileMode{"/usr/bin/bash": 0o755},
		env:   map[string]string{"PATH": "/usr/bin"}}
	m := detect(context.Background(), f.inputs())
	if len(m.Shells) != 1 || m.Shells[0].Path != "/usr/bin/bash" {
		t.Fatalf("shells %+v", m.Shells)
	}
}
