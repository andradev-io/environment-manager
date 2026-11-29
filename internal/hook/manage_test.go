package hook

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/shell"
)

var fixedNow = time.Date(2026, 11, 29, 10, 11, 12, 0, time.UTC)

func fixedOpts() ApplyOptions { return ApplyOptions{Now: func() time.Time { return fixedNow }} }

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readString(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func linuxEnv(home string) Env {
	return Env{GOOS: "linux", Home: home, Getenv: func(string) string { return "" }}
}

var testParams = Params{Exe: "/opt/envmgr", DefaultSelection: "/s/selected.json", GOOS: "linux"}

func TestInspectStates(t *testing.T) {
	block := bashBlock(t)
	old, _ := Block(shell.Bash, "/old/envmgr", "linux")
	for _, c := range []struct {
		name    string
		content *string // nil: no file
		want    State
		manual  []int
	}{
		{"absent", nil, StateAbsent, nil},
		{"empty", ptr(""), StateNoBlock, nil},
		{"no block", ptr("alias ll='ls -l'\n"), StateNoBlock, nil},
		{"current", ptr("a\n\n" + block), StateCurrent, nil},
		{"stale", ptr("a\n\n" + old), StateStale, nil},
		{"two blocks", ptr(block + "\n" + block), StateStale, nil},
		{"manual", ptr("a\n" + `eval "$(envmgr hook bash)"` + "\n"), StateManual, []int{2}},
		{"manual path", ptr("  eval \"$('/usr/local/bin/envmgr' hook bash)\"\nb\n"), StateManual, []int{1}},
		{"commented manual", ptr("# eval \"$(envmgr hook bash)\"\n"), StateNoBlock, nil},
		{"other shell", ptr(`eval "$(envmgr hook zsh)"` + "\n"), StateNoBlock, nil},
		{"not envmgr", ptr(`eval "$(myenvmgr hook bash)"` + "\n"), StateNoBlock, nil},
		{"install flag", ptr("alias h='envmgr hook --install bash'\n"), StateNoBlock, nil},
		{"damaged", ptr("a\n" + BeginMarker + "\n" + keep + "\n"), StateDamaged, nil},
		{"utf-16", ptr(utf16File("x\r\n", false)), StateUnsupportedEncoding, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			rc := filepath.Join(home, ".bashrc")
			if c.content != nil {
				writeFile(t, rc, *c.content)
			}
			sts, err := Inspect(shell.Bash, linuxEnv(home), testParams)
			if err != nil || len(sts) != 1 {
				t.Fatalf("Inspect: %v %v", sts, err)
			}
			s := sts[0]
			if s.State != c.want || s.Path != rc || s.Block != block || s.Variant != "" {
				t.Fatalf("state %v (want %v): %+v", s.State, c.want, s)
			}
			if !equalInts(s.ManualLines, c.manual) {
				t.Errorf("manual lines %v, want %v", s.ManualLines, c.manual)
			}
			if s.Installed() != (c.want == StateCurrent || c.want == StateManual) {
				t.Errorf("Installed() = %v", s.Installed())
			}
			switch c.want {
			case StateDamaged:
				if !errors.Is(s.Err, ErrDamaged) || !errors.Is(s.Plan(OpInstall).Refused, ErrDamaged) || s.Describe(OpInstall) != "damaged" {
					t.Errorf("damaged: %v %q", s.Err, s.Describe(OpInstall))
				}
			case StateUnsupportedEncoding:
				if !errors.Is(s.Err, ErrUnsupportedEncoding) || s.Describe(OpUninstall) != "unsupported encoding" {
					t.Errorf("encoding: %v %q", s.Err, s.Describe(OpUninstall))
				}
			default:
				if s.Err != nil {
					t.Errorf("Err = %v", s.Err)
				}
			}
			if c.content != nil {
				if got := readString(t, rc); got != *c.content {
					t.Errorf("Inspect changed the file: %q", got)
				}
			}
			if names := dirNames(t, home); len(names) > 1 || (c.content == nil && len(names) != 0) {
				t.Errorf("Inspect created files: %v", names)
			}
		})
	}
}

func ptr(s string) *string { return &s }

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestInspectManualPowerShell(t *testing.T) {
	for _, line := range []string{
		"envmgr hook powershell | Out-String | Invoke-Expression",
		"& 'C:\\Tools\\envmgr.exe' hook pwsh | Out-String | Invoke-Expression",
		"& ('C:\\Tools\\EnvMgr.exe') hook PowerShell | Out-String | Invoke-Expression",
	} {
		s := InspectFile(shell.PowerShell, filepath.Join(t.TempDir(), "p.ps1"), "")
		if s.State != StateAbsent {
			t.Fatalf("absent: %v", s.State)
		}
		p := filepath.Join(t.TempDir(), "p.ps1")
		writeFile(t, p, "Set-Alias g git\r\n"+line+"\r\n")
		if s := InspectFile(shell.PowerShell, p, "blk"); s.State != StateManual || !equalInts(s.ManualLines, []int{2}) {
			t.Errorf("%q: %v %v", line, s.State, s.ManualLines)
		}
	}
}

// A path that cannot be read (here a folder) is unreadable: refused for both
// operations, and the other files are still inspected.
func TestInspectUnreadable(t *testing.T) {
	home := t.TempDir()
	rc := filepath.Join(home, ".bashrc")
	if err := os.Mkdir(rc, 0o755); err != nil {
		t.Fatal(err)
	}
	s := InspectFile(shell.Bash, rc, bashBlock(t))
	if s.State != StateUnreadable || !errors.Is(s.Err, ErrUnreadable) {
		t.Fatalf("%v %v", s.State, s.Err)
	}
	for _, op := range []Op{OpInstall, OpUninstall} {
		c := s.Plan(op)
		if !errors.Is(c.Refused, ErrUnreadable) || c.Changed || s.Describe(op) != "unreadable" {
			t.Errorf("op %d: %+v %q", op, c, s.Describe(op))
		}
		if _, err := ApplyChange(c, fixedOpts()); !errors.Is(err, ErrUnreadable) {
			t.Errorf("ApplyChange: %v", err)
		}
	}
	if fi, err := os.Stat(rc); err != nil || !fi.IsDir() {
		t.Errorf("folder changed: %v %v", fi, err)
	}
	if got := strings.Join(dirNames(t, home), " "); got != ".bashrc" {
		t.Errorf("files: %s", got)
	}
}

// A dangling symlink reads as absent; installing is refused as not writable.
func TestInspectDanglingSymlink(t *testing.T) {
	home := t.TempDir()
	rc := filepath.Join(home, ".bashrc")
	if err := os.Symlink(filepath.Join(home, "missing"), rc); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	s := InspectFile(shell.Bash, rc, bashBlock(t))
	if s.State != StateAbsent || s.Real != "" {
		t.Fatalf("%+v", s)
	}
	if c := s.Plan(OpInstall); !errors.Is(c.Refused, ErrNotWritable) || s.Describe(OpInstall) != "not writable" {
		t.Errorf("install: %v", c.Refused)
	}
	if s.Describe(OpUninstall) != "not installed" {
		t.Errorf("uninstall: %q", s.Describe(OpUninstall))
	}
	rs := ApplyFiles(PlanFiles([]FileState{s}, OpInstall, nil), fixedOpts())
	if len(rs) != 1 || !errors.Is(rs[0].Err, ErrNotWritable) || rs[0].Backup != "" {
		t.Errorf("ApplyFiles: %+v", rs)
	}
	if fi, err := os.Lstat(rc); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("link replaced: %v %v", fi, err)
	}
}

// Real is the file a write goes to, for example a profile linked from a
// dotfiles repository.
func TestInspectRealPath(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "dotfiles", "bashrc")
	writeFile(t, repo, "a\n")
	rc := filepath.Join(home, ".bashrc")
	if err := os.Symlink(repo, rc); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	s := InspectFile(shell.Bash, rc, bashBlock(t))
	want, _ := filepath.EvalSymlinks(repo)
	if s.State != StateNoBlock || s.Real != want {
		t.Errorf("%v %q (want %q)", s.State, s.Real, want)
	}
	plain := filepath.Join(home, ".zshrc")
	writeFile(t, plain, "a\n")
	wantPlain, _ := filepath.EvalSymlinks(plain)
	if s := InspectFile(shell.Zsh, plain, ""); s.Real != wantPlain {
		t.Errorf("plain file Real = %q", s.Real)
	}
}

func TestInspectPowerShellVariantsAndPlanFiles(t *testing.T) {
	home := t.TempDir()
	e := Env{GOOS: "windows", Home: home, Getenv: func(string) string { return "" }}
	p := Params{Exe: `C:\bin\envmgr.exe`, DefaultSelection: `C:\s\selected.json`, GOOS: "windows"}
	sts, err := Inspect(shell.PowerShell, e, p)
	if err != nil || len(sts) != 2 {
		t.Fatalf("%v %v", sts, err)
	}
	if sts[0].Variant != VariantWindowsPowerShell || sts[1].Variant != VariantPwsh {
		t.Errorf("variants %q %q", sts[0].Variant, sts[1].Variant)
	}
	// Only the PowerShell 7 profile.
	cs := PlanFiles(sts, OpInstall, func(s FileState) bool { return s.Variant == VariantPwsh })
	if len(cs) != 1 || cs[0].Path != sts[1].Path || !cs[0].Changed {
		t.Fatalf("PlanFiles: %+v", cs)
	}
	for _, r := range ApplyFiles(cs, fixedOpts()) {
		if r.Err != nil || r.Backup != "" {
			t.Fatalf("apply: %+v", r)
		}
	}
	if _, err := os.Stat(sts[0].Path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unselected 5.1 profile written: %v", err)
	}
	again, _ := Inspect(shell.PowerShell, e, p)
	if again[0].State != StateAbsent || again[1].State != StateCurrent {
		t.Errorf("after: %v %v", again[0].State, again[1].State)
	}
	if len(PlanFiles(again, OpInstall, nil)) != 2 {
		t.Error("nil selection does not plan every file")
	}
	if sts, _ := Inspect(shell.PowerShell, linuxEnv(home), testParams); len(sts) != 1 || sts[0].Variant != VariantPwsh {
		t.Errorf("linux variant: %+v", sts)
	}
	if _, err := Inspect(shell.Cmd, linuxEnv(home), testParams); !errors.Is(err, ErrCmdUnsupported) {
		t.Errorf("cmd: %v", err)
	}
	if _, err := Inspect(shell.Bash, Env{}, testParams); err == nil {
		t.Error("no home accepted")
	}
	if _, err := Inspect(shell.Bash, linuxEnv(home), Params{Exe: "/a\nb"}); err == nil {
		t.Error("control character in exe accepted")
	}
}

// Install then uninstall: one backup holding the original content, made
// before the first change only; Inspect then reports the new state.
func TestApplyChangeOneTimeBackup(t *testing.T) {
	home := t.TempDir()
	rc := filepath.Join(home, ".bashrc")
	writeFile(t, rc, "alias ll='ls -l'\n")
	if runtime.GOOS != "windows" {
		if err := os.Chmod(rc, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	e := linuxEnv(home)
	sts, _ := Inspect(shell.Bash, e, testParams)
	c := sts[0].Plan(OpInstall)
	if need, err := NeedsBackup(c); err != nil || !need {
		t.Fatalf("NeedsBackup: %v %v", need, err)
	}
	bak, err := ApplyChange(c, fixedOpts())
	want := rc + BackupInfix + "20261129-101112"
	if err != nil || bak != want {
		t.Fatalf("ApplyChange: %q %v (want %q)", bak, err, want)
	}
	if got := readString(t, bak); got != "alias ll='ls -l'\n" {
		t.Errorf("backup content %q", got)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(bak); fi.Mode().Perm() != 0o640 {
			t.Errorf("backup mode %v", fi.Mode())
		}
	}
	if baks, err := Backups(rc); err != nil || len(baks) != 1 || baks[0] != bak {
		t.Errorf("Backups: %v %v", baks, err)
	}
	sts, _ = Inspect(shell.Bash, e, testParams)
	if sts[0].State != StateCurrent {
		t.Fatalf("after install: %v", sts[0].State)
	}
	// Uninstall changes the file again: no second backup.
	u := sts[0].Plan(OpUninstall)
	if need, _ := NeedsBackup(u); need {
		t.Error("second backup wanted")
	}
	if bak, err := ApplyChange(u, ApplyOptions{Now: func() time.Time { return fixedNow.Add(time.Hour) }}); err != nil || bak != "" {
		t.Fatalf("uninstall: %q %v", bak, err)
	}
	if got := readString(t, rc); got != "alias ll='ls -l'\n" {
		t.Errorf("after uninstall %q", got)
	}
	if got := strings.Join(dirNames(t, home), " "); got != ".bashrc .bashrc"+BackupInfix+"20261129-101112" {
		t.Errorf("files: %s", got)
	}
}

func TestApplyChangeNoBackupCases(t *testing.T) {
	block := bashBlock(t)
	dir := t.TempDir()
	// A new file and an empty file get no backup.
	newFile := filepath.Join(dir, "new")
	if bak, err := ApplyChange(PlanInstall(newFile, "", false, block), fixedOpts()); err != nil || bak != "" {
		t.Errorf("new file: %q %v", bak, err)
	}
	empty := filepath.Join(dir, "empty")
	writeFile(t, empty, "")
	if bak, err := ApplyChange(PlanInstall(empty, "", true, block), fixedOpts()); err != nil || bak != "" {
		t.Errorf("empty file: %q %v", bak, err)
	}
	// NoBackup.
	nb := filepath.Join(dir, "nobackup")
	writeFile(t, nb, "a\n")
	if bak, err := ApplyChange(PlanInstall(nb, "a\n", true, block), ApplyOptions{NoBackup: true}); err != nil || bak != "" {
		t.Errorf("NoBackup: %q %v", bak, err)
	}
	// Nothing to change.
	if bak, err := ApplyChange(PlanInstall(nb, readString(t, nb), true, block), fixedOpts()); err != nil || bak != "" {
		t.Errorf("unchanged: %q %v", bak, err)
	}
	// A dotfiles backup next to the file is not this backup.
	df := filepath.Join(dir, "df")
	writeFile(t, df, "a\n")
	writeFile(t, df+".envmgr-bak-20250101-000000", "older\n")
	if bak, err := ApplyChange(PlanInstall(df, "a\n", true, block), fixedOpts()); err != nil || bak == "" {
		t.Errorf("next to a dotfiles backup: %q %v", bak, err)
	}
	if got := strings.Join(dirNames(t, dir), " "); got != "df df.envmgr-bak-20250101-000000 df"+BackupInfix+"20261129-101112 empty new nobackup" {
		t.Errorf("files: %s", got)
	}
}

// A name already taken (a user's file, even a link) is never overwritten.
func TestApplyChangeBackupNameTaken(t *testing.T) {
	dir := t.TempDir()
	rc := filepath.Join(dir, ".bashrc")
	writeFile(t, rc, "a\n")
	taken := BackupName(rc, fixedNow)
	writeFile(t, taken, "mine\n")
	want := taken + "-2"
	// A dangling link in the next slot, where symlinks work: the link and its
	// target stay.
	link := false
	if err := os.Symlink(filepath.Join(dir, "victim"), taken+"-2"); err == nil {
		link, want = true, taken+"-3"
	}
	// ApplyChange would see these as the existing backup and make none (the
	// name is taken only in a race), so check the name selection directly.
	bak, err := writeBackup(rc, "a\n", fixedNow)
	if err != nil || bak != want {
		t.Fatalf("writeBackup: %q %v (want %q)", bak, err, want)
	}
	if got := readString(t, taken); got != "mine\n" {
		t.Errorf("user file changed: %q", got)
	}
	if link {
		if fi, err := os.Lstat(taken + "-2"); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("taken link changed: %v %v", fi, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "victim")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("link target created: %v", err)
		}
	}
	if got := readString(t, bak); got != "a\n" {
		t.Errorf("backup %q", got)
	}
	// No temp file is left.
	for _, n := range dirNames(t, dir) {
		if strings.Contains(n, ".envmgr-tmp") {
			t.Errorf("temp left: %s", n)
		}
	}
}

// Without hard links the backup is created exclusively: a taken name is
// still skipped, and no temp file is left.
func TestApplyChangeBackupWithoutHardLinks(t *testing.T) {
	linkFile = func(string, string) error { return errors.New("hard links not supported") }
	t.Cleanup(func() { linkFile = os.Link })
	dir := t.TempDir()
	rc := filepath.Join(dir, ".bashrc")
	writeFile(t, rc, "a\n")
	bak, err := ApplyChange(PlanInstall(rc, "a\n", true, bashBlock(t)), fixedOpts())
	if err != nil || bak != BackupName(rc, fixedNow) || readString(t, bak) != "a\n" {
		t.Fatalf("%q %v", bak, err)
	}
	writeFile(t, rc+"2", "b\n")
	writeFile(t, BackupName(rc+"2", fixedNow), "mine\n")
	if bak, err := writeBackup(rc+"2", "b\n", fixedNow); err != nil || bak != BackupName(rc+"2", fixedNow)+"-2" || readString(t, bak) != "b\n" {
		t.Errorf("taken name: %q %v", bak, err)
	}
	if got := readString(t, BackupName(rc+"2", fixedNow)); got != "mine\n" {
		t.Errorf("user file changed: %q", got)
	}
	for _, n := range dirNames(t, dir) {
		if strings.Contains(n, ".envmgr-tmp") {
			t.Errorf("temp left: %s", n)
		}
	}
}

// The file changed after Inspect: nothing is written, no backup is made.
func TestApplyChangeRefusesChangedFile(t *testing.T) {
	dir := t.TempDir()
	rc := filepath.Join(dir, ".bashrc")
	writeFile(t, rc, "a\n")
	s := InspectFile(shell.Bash, rc, bashBlock(t))
	writeFile(t, rc, "a\nmine\n")
	rs := ApplyFiles([]Change{s.Plan(OpInstall)}, fixedOpts())
	if !errors.Is(rs[0].Err, ErrChangedOnDisk) || RefusalWord(rs[0].Err) != "changed" {
		t.Fatalf("%+v", rs)
	}
	if got := readString(t, rc); got != "a\nmine\n" {
		t.Errorf("file written: %q", got)
	}
	// Deleted meanwhile: also refused, and not recreated.
	os.Remove(rc)
	if _, err := ApplyChange(s.Plan(OpInstall), fixedOpts()); !errors.Is(err, ErrChangedOnDisk) {
		t.Errorf("deleted: %v", err)
	}
	if got := strings.Join(dirNames(t, dir), " "); got != "" {
		t.Errorf("files: %s", got)
	}
}

// Two profile paths that are links to one file: the second change finds the
// first one's result and writes nothing.
func TestApplyFilesSameFileTwice(t *testing.T) {
	home := t.TempDir()
	e := Env{GOOS: "windows", Home: home, Getenv: func(string) string { return "" }}
	p := Params{Exe: `C:\bin\envmgr.exe`, DefaultSelection: `C:\s\selected.json`, GOOS: "windows"}
	paths, _ := ProfilePaths(shell.PowerShell, e)
	writeFile(t, paths[0], "Set-Alias g git\r\n")
	if err := os.MkdirAll(filepath.Dir(paths[1]), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(paths[0], paths[1]); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	sts, _ := Inspect(shell.PowerShell, e, p)
	rs := ApplyFiles(PlanFiles(sts, OpInstall, nil), fixedOpts())
	if len(rs) != 2 || rs[0].Err != nil || rs[1].Err != nil || rs[0].Backup == "" || rs[1].Backup != "" {
		t.Fatalf("%+v", rs)
	}
	if got := readString(t, paths[0]); strings.Count(got, BeginMarker) != 1 {
		t.Errorf("content %q", got)
	}
	if fi, err := os.Lstat(paths[1]); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("link replaced: %v %v", fi, err)
	}
}

// Refused files stay byte-identical and get no backup; ApplyFiles goes on.
func TestApplyFilesRefusedFilesUntouched(t *testing.T) {
	block := bashBlock(t)
	dir := t.TempDir()
	damaged := filepath.Join(dir, "damaged")
	dContent := "a\n" + BeginMarker + "\n" + keep + "\n"
	writeFile(t, damaged, dContent)
	enc := filepath.Join(dir, "utf16")
	eContent := utf16File("x\r\n", false)
	writeFile(t, enc, eContent)
	ro := filepath.Join(dir, "readonly")
	writeFile(t, ro, "a\n")
	if err := os.Chmod(ro, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(ro, 0o644) })
	good := filepath.Join(dir, "good")
	writeFile(t, good, "a\n")
	var sts []FileState
	for _, p := range []string{damaged, enc, ro, good} {
		sts = append(sts, InspectFile(shell.Bash, p, block))
	}
	rs := ApplyFiles(PlanFiles(sts, OpInstall, nil), fixedOpts())
	for i, want := range []error{ErrDamaged, ErrUnsupportedEncoding, ErrNotWritable, nil} {
		if !errors.Is(rs[i].Err, want) || (want == nil) != (rs[i].Err == nil) {
			t.Errorf("%s: %v (want %v)", rs[i].Change.Path, rs[i].Err, want)
		}
	}
	for p, want := range map[string]string{damaged: dContent, enc: eContent, ro: "a\n"} {
		if got := readString(t, p); got != want {
			t.Errorf("%s changed: %q", p, got)
		}
		if baks, _ := Backups(p); len(baks) != 0 {
			t.Errorf("%s: backup made: %v", p, baks)
		}
	}
	if !strings.Contains(readString(t, good), BeginMarker) || rs[3].Backup == "" {
		t.Errorf("good file: %+v", rs[3])
	}
	// An edited Change is still not written while Refused is set.
	c := sts[0].Plan(OpInstall)
	c.After, c.Changed = "overwritten\n", true
	if _, err := ApplyChange(c, fixedOpts()); !errors.Is(err, ErrDamaged) || readString(t, damaged) != dContent {
		t.Errorf("edited refused change: %v", err)
	}
}

// Killed after the backup and before the profile write (G4): the next run
// writes the profile and makes no second backup.
func TestApplyChangeInterruptedAfterBackup(t *testing.T) {
	home := t.TempDir()
	rc := filepath.Join(home, ".bashrc")
	writeFile(t, rc, "a\n")
	stop := errors.New("killed")
	stageHook = func(stage string) error {
		if stage == "backup" {
			return stop
		}
		return nil
	}
	sts, _ := Inspect(shell.Bash, linuxEnv(home), testParams)
	bak, err := ApplyChange(sts[0].Plan(OpInstall), fixedOpts())
	stageHook = nil
	if !errors.Is(err, stop) || bak == "" {
		t.Fatalf("%q %v", bak, err)
	}
	if got := readString(t, rc); got != "a\n" {
		t.Fatalf("profile written: %q", got)
	}
	sts, _ = Inspect(shell.Bash, linuxEnv(home), testParams)
	if sts[0].State != StateNoBlock {
		t.Fatalf("state %v", sts[0].State)
	}
	bak2, err := ApplyChange(sts[0].Plan(OpInstall), ApplyOptions{Now: func() time.Time { return fixedNow.Add(time.Minute) }})
	if err != nil || bak2 != "" {
		t.Fatalf("rerun: %q %v", bak2, err)
	}
	if got := readString(t, bak); got != "a\n" {
		t.Errorf("backup %q", got)
	}
	if got := strings.Join(dirNames(t, home), " "); got != ".bashrc "+filepath.Base(bak) {
		t.Errorf("files: %s", got)
	}
	if sts, _ := Inspect(shell.Bash, linuxEnv(home), testParams); sts[0].State != StateCurrent {
		t.Errorf("not converged: %v", sts[0].State)
	}
}

func TestDescribeChangeWords(t *testing.T) {
	block := bashBlock(t)
	old, _ := Block(shell.Bash, "/old/envmgr", "linux")
	for _, c := range []struct {
		ch   Change
		op   Op
		want string
	}{
		{PlanInstall("/h/x", "", false, block), OpInstall, "created"},
		{PlanInstall("/h/x", "a\n", true, block), OpInstall, "installed"},
		{PlanInstall("/h/x", old, true, block), OpInstall, "updated"},
		{PlanInstall("/h/x", block, true, block), OpInstall, "already installed"},
		{PlanUninstall("/h/x", block, true), OpUninstall, "removed"},
		{PlanUninstall("/h/x", "a\n", true), OpUninstall, "not installed"},
		{PlanUninstall("/h/x", BeginMarker+"\n", true), OpUninstall, "damaged"},
	} {
		if got := DescribeChange(c.ch, c.op); got != c.want {
			t.Errorf("%q: %q, want %q", c.ch.Before, got, c.want)
		}
	}
	for s, want := range map[State]string{StateAbsent: "absent", StateNoBlock: "no block", StateCurrent: "current", StateStale: "stale",
		StateManual: "manual", StateDamaged: "damaged", StateUnsupportedEncoding: "unsupported encoding", StateUnreadable: "unreadable"} {
		if s.String() != want {
			t.Errorf("%d: %q", s, s.String())
		}
	}
}
