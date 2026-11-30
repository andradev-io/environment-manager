package install

import (
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

func winWorld(t *testing.T, m platform.Machine) *world {
	return newWorld(t, m, []platform.ManagerInfo{wingetInfo, scoopInfo, chocoInfo})
}

// jq by winget (the default order), ripgrep by choco, git by scoop.
func winRequest(w *world) packages.Request {
	return w.file("version: 1\ngroups:\n  g:\n    - jq\n    - ripgrep: {via: choco}\n    - git: {via: scoop}\n", "g")
}

func queried(m *fakeMachine, sub string) bool {
	for _, q := range m.queries {
		if strings.Contains(q.Path, sub) {
			return true
		}
	}
	return false
}

// An elevated terminal: choco runs under the main confirmation; nothing
// found through PATH or in a user-writable folder starts, queries included,
// without AllowElevated; every line is marked.
func TestElevatedWindowsTerminal(t *testing.T) {
	for _, unattended := range []bool{false, true} {
		w := winWorld(t, elevated(winMachine))
		o := Options{Unattended: unattended, AcceptAgreements: true}
		p := w.prepare(winRequest(w), o)
		if got := p.AdminRefused(); !slices.Equal(got, []string{"jq", "git"}) {
			t.Errorf("admin refused %q", got)
		}
		if queried(w.m, "winget") || queried(w.m, "powershell") {
			t.Errorf("a user-writable program was queried as administrator")
		}
		for _, n := range []string{"jq", "git"} {
			it := itemOf(t, p.Items(), n)
			if it.Outcome != NeedsPerson || !strings.Contains(it.Reason, "not checked as administrator") || !strings.Contains(it.Reason, "--allow-elevated") {
				t.Errorf("%s %+v", n, it)
			}
		}
		rep := w.run(p)
		for _, a := range attached(w.m) {
			if !strings.Contains(a, `choco.exe install ripgrep`) {
				t.Errorf("ran %s", a)
			}
		}
		if it := itemOf(t, rep.Items, "ripgrep"); it.Outcome != Installed || !it.Elevated {
			t.Errorf("ripgrep %+v", it)
		}
	}
	// With --allow-elevated everything runs, marked.
	w := winWorld(t, elevated(winMachine))
	p := w.prepare(winRequest(w), Options{AllowElevated: true})
	for _, s := range p.Steps() {
		if s.Marker != markerAdmin || !strings.HasSuffix(s.Line(), "(runs as administrator)") {
			t.Errorf("unmarked: %s", s.Line())
		}
	}
	for _, l := range p.PrintLines() {
		if !strings.HasSuffix(l, "# runs as administrator") {
			t.Errorf("print line %s", l)
		}
	}
	var b strings.Builder
	if err := p.WritePreview(&b); err != nil || !strings.Contains(b.String(), "Will run as administrator (3):") {
		t.Errorf("preview:\n%s", b.String())
	}
	rep := w.run(p)
	for _, n := range []string{"jq", "ripgrep", "git"} {
		if it := itemOf(t, rep.Items, n); it.Outcome != Installed || !it.Elevated {
			t.Errorf("%s %+v", n, it)
		}
	}
	if !slices.Equal(rep.NewShell, []string{"jq", "ripgrep", "git"}) {
		t.Errorf("new shell %q", rep.NewShell)
	}
}

// A normal terminal: choco needs an elevated one (envmgr never elevates on
// Windows); winget and scoop run.
func TestWindowsNormalTerminal(t *testing.T) {
	w := winWorld(t, winMachine)
	p := w.prepare(winRequest(w), Options{})
	it := itemOf(t, p.Items(), "ripgrep")
	if it.Outcome != NeedsPerson || !strings.Contains(it.Reason, "elevated") || !strings.Contains(it.Command, "choco.exe install ripgrep") {
		t.Errorf("ripgrep %+v", it)
	}
	rep := w.run(p)
	for _, a := range attached(w.m) {
		l := strings.ToLower(a)
		if strings.Contains(l, "runas") || strings.Contains(l, "cmd.exe") || strings.Contains(l, "choco") {
			t.Errorf("ran %s", a)
		}
	}
	scoop := w.m.attachs[len(w.m.attachs)-1]
	want := []string{"-NoProfile", "-File", scoopInfo.Path, "install", "main/git"}
	if scoop.Path != `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe` || !slices.Equal(scoop.Args, want) {
		t.Errorf("scoop ran as %s %q", scoop.Path, scoop.Args)
	}
	if it := itemOf(t, rep.Items, "jq"); it.Outcome != Installed || it.Elevated {
		t.Errorf("jq %+v", it)
	}
}

// choco's folder is judged again just before choco runs.
func TestChocoFolderCheckedAgainBeforeRunning(t *testing.T) {
	w := winWorld(t, elevated(winMachine))
	p := w.prepare(winRequest(w), Options{})
	w.chocoErr = errors.New("Users may change C:\\ProgramData\\chocolatey")
	rep := w.run(p)
	if len(w.m.attachs) != 0 {
		t.Errorf("ran %q", attached(w.m))
	}
	if it := itemOf(t, rep.Items, "ripgrep"); it.Outcome != NeedsPerson || !strings.Contains(it.Reason, "does not run choco") {
		t.Errorf("ripgrep %+v", it)
	}
}

// choco untrusted at Prepare: not even queried.
func TestUntrustedChocoIsNotQueried(t *testing.T) {
	w := winWorld(t, elevated(winMachine))
	w.chocoErr = errors.New("untrusted")
	w.prepare(winRequest(w), Options{})
	if queried(w.m, "choco") {
		t.Error("choco was queried")
	}
}

// Unattended choco without --accept-agreements is not run.
func TestChocoUnattendedNeedsAgreements(t *testing.T) {
	w := winWorld(t, elevated(winMachine))
	p := w.prepare(winRequest(w), Options{Unattended: true})
	it := itemOf(t, p.Items(), "ripgrep")
	if it.Outcome != NeedsPerson || !strings.Contains(it.Reason, "--accept-agreements") {
		t.Errorf("%+v", it)
	}
}

// The Windows queries look only at local drive paths.
func TestWindowsFilesGuard(t *testing.T) {
	w := newWindowsFiles(fakeFiles{newMachine(t)})
	for _, p := range []string{`\\server\share\scoop`, `C:/x`, `C:\a\..\b`, `C:\a:b`, "C:\\a\x1b"} {
		if _, err := w.Stat(p); !errors.Is(err, errFileRefused) {
			t.Errorf("%q: %v", p, err)
		}
	}
	remote := newWindowsFiles(remoteFiles{})
	if _, err := remote.Stat(`Z:\scoop\apps\jq`); !errors.Is(err, platform.ErrDriveRefused) {
		t.Errorf("a remote drive was looked at: %v", err)
	}
	if _, err := newWindowsFiles(fakeFiles{newMachine(t)}).Stat(`C:\Users\ana\scoop\apps\jq`); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a local path was refused: %v", err)
	}
	// A probe that cannot describe drives refuses every path.
	if _, err := newWindowsFiles(noDrives{}).Stat(`C:\x`); !errors.Is(err, errFileRefused) {
		t.Errorf("no drive probe: %v", err)
	}
}

type noDrives struct{}

func (noDrives) Stat(p string) (fs.FileInfo, error)      { return nil, fs.ErrNotExist }
func (noDrives) ReadDir(p string) ([]fs.DirEntry, error) { return nil, fs.ErrNotExist }
func (noDrives) ReadFile(p string) ([]byte, error)       { return nil, fs.ErrNotExist }

type remoteFiles struct{ fakeFiles }

func (remoteFiles) Drive(byte) (platform.DriveInfo, error) {
	return platform.DriveInfo{Device: `\Device\LanmanRedirector\;Z:0\server\share`, Type: platform.DriveRemote}, nil
}

// scoop's presence comes from its app folders.
func TestScoopPresenceFromFiles(t *testing.T) {
	w := winWorld(t, winMachine)
	for _, p := range []string{`C:\Users\ana\scoop\apps\git`, `C:\Users\ana\scoop\apps\git\current`} {
		w.m.files[p] = true
	}
	w.m.files[`C:\Users\ana\scoop\apps\git\current\scoop-manifest.json`] = false
	p := w.prepare(w.file("version: 1\ngroups:\n  g:\n    - git: {via: scoop}\n", "g"), Options{})
	if it := itemOf(t, p.Items(), "git"); it.Outcome != Already {
		t.Errorf("%+v", it)
	}
	_ = pkgid.Scoop
}
