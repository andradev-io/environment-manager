package steps

// Windows junction regressions of the last fix round (F5 hook profile
// folders, F1 link sources). filepath.EvalSymlinks does not follow
// junctions, so the steps took a junctioned folder for the folder it is
// named as. Each test failed on the code before the fix (ff7fc80). Junctions
// are made inside the test's temp folder only.

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/shell"
)

func mkJunction(t *testing.T, link, target string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
}

// retarget points the junction link at target instead.
func retarget(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	mkJunction(t, link, target)
}

// psFixture is a Windows machine with both PowerShell profiles (no policy
// probe: there is no System32 here).
func psFixture(t *testing.T) *fixture {
	f := newFixture(t)
	f.env.HookEnv.GOOS = "windows"
	f.env.Machine = platform.Machine{OS: "windows", Arch: "amd64", Shells: []platform.Shell{
		{Kind: shell.PowerShell, Variant: "windows-powershell"}, {Kind: shell.PowerShell, Variant: "pwsh"}}}
	f.d.o.Hook.Exe = `C:\envmgr-test-bin\envmgr.exe`
	return f
}

const psProfile = "Microsoft.PowerShell_profile.ps1"

// F5: Documents\PowerShell and Documents\WindowsPowerShell are junctions to
// folders outside home: --yes writes neither and names the real files; the
// attended preview names them, says they are outside home, and where the
// backup really goes.
func TestHookJunctionedProfileFoldersOutsideHome(t *testing.T) {
	f := psFixture(t)
	docs := filepath.Join(f.home, "Documents")
	ps7, ps5 := filepath.Join(f.root, "outside", "ps7"), filepath.Join(f.root, "outside", "ps5")
	mkJunction(t, filepath.Join(docs, "PowerShell"), ps7)
	mkJunction(t, filepath.Join(docs, "WindowsPowerShell"), ps5)
	if err := os.WriteFile(filepath.Join(ps7, psProfile), []byte("x=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, op, err := runHook(t, f, hookYes(f, "powershell"))
	if op != nil {
		res, out := runOp(t, op, true)
		t.Errorf("--yes prepared writes outside home: %v\n%s", res.Outcome, out)
	} else if !isPersonNeeded(err) {
		t.Errorf("--yes: %v", err)
	} else {
		var pn *setup.PersonNeeded
		errors.As(err, &pn)
		for _, real := range []string{filepath.Join(ps7, psProfile), filepath.Join(ps5, psProfile)} {
			if !strings.Contains(strings.ToLower(leftoverText(pn.Leftovers)), strings.ToLower(real)) {
				t.Errorf("the real file %s is not named: %+v", real, pn.Leftovers)
			}
		}
	}
	if readFile(t, filepath.Join(ps7, psProfile)) != "x=1\n" {
		t.Fatal("the profile outside home was written")
	}
	if _, err := os.Stat(filepath.Join(ps5, psProfile)); err == nil {
		t.Fatal("the 5.1 profile outside home was created")
	}

	env := f.newEnv(nil)
	st := f.detect(setup.IDHook, env)
	ask := &scripted{t: t, many: map[string][]string{AnswerHookShells: {"1"}}}
	op, err = prepare(t, f.step(setup.IDHook), env, st, ask)
	if err != nil || op == nil {
		t.Fatalf("attended: %v %v", op, err)
	}
	p := strings.ToLower(previewText(op))
	for _, want := range []string{filepath.Join(ps7, psProfile), filepath.Join(ps5, psProfile), "outside your home", "really " + filepath.Join(ps7, psProfile)} {
		if !strings.Contains(p, strings.ToLower(want)) {
			t.Errorf("the preview lacks %q:\n%s", want, p)
		}
	}
	if op.Confirmation().Unattended {
		t.Error("a write outside home may be confirmed by --yes")
	}
}

// F5: the profile folder is a junction inside home when previewed and points
// outside home when Run starts: nothing is written.
func TestHookRunRechecksJunction(t *testing.T) {
	f := psFixture(t)
	docs := filepath.Join(f.home, "Documents")
	inside, outside := filepath.Join(f.home, "ps-real"), filepath.Join(f.root, "outside", "ps")
	j := filepath.Join(docs, "PowerShell")
	mkJunction(t, j, inside)
	mkJunction(t, filepath.Join(docs, "WindowsPowerShell"), filepath.Join(f.home, "ps5-real"))
	_, op, err := runHook(t, f, hookYes(f, "powershell"))
	if err != nil || op == nil {
		t.Fatalf("--yes inside home: %v %v", op, err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	retarget(t, j, outside)
	res, out := runOp(t, op, true)
	if res.Outcome != setup.Failed {
		t.Errorf("outcome %v\n%s", res.Outcome, out)
	}
	if _, err := os.Stat(filepath.Join(outside, psProfile)); err == nil {
		t.Errorf("written through the retargeted junction:\n%s", out)
	}
}

// A Documents folder (or home) that is itself a junction elsewhere keeps
// working: the roots are resolved the same way as the files.
func TestHookJunctionedDocumentsStillWorks(t *testing.T) {
	f := psFixture(t)
	real := filepath.Join(f.root, "redirected-docs")
	mkJunction(t, filepath.Join(f.home, "Documents"), real)
	_, op, err := runHook(t, f, hookYes(f, "powershell"))
	if err != nil || op == nil {
		t.Fatalf("--yes: %v %v", op, err)
	}
	res, out := runOp(t, op, true)
	if res.Outcome != setup.Done {
		t.Fatalf("outcome %v (%v)\n%s", res.Outcome, res.Err, out)
	}
	if _, err := os.Stat(filepath.Join(real, "PowerShell", psProfile)); err != nil {
		t.Errorf("not written in the redirected Documents: %v", err)
	}
}

// F1: the link source is a junction inside the repository; it is pointed at
// another folder of the repository after the preview: copy mode leaves the
// entry alone instead of copying content nobody saw.
func TestLinkRunRefusesRetargetedJunctionSource(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.root, "repo")
	writeRepo(t, repo, map[string]string{"a/init.lua": "-- previewed\n", "b/init.lua": "-- never previewed\n"}, link{Src: "nvim", Dest: "~/.config/nvim"})
	src := filepath.Join(repo, "nvim")
	mkJunction(t, src, filepath.Join(repo, "a"))
	f.register(repo, "")
	y := yesEnv(f, map[string]string{AnswerLinkMode: LinkModeCopy})
	st := f.detect(setup.IDLink, y)
	op, err := prepare(t, f.step(setup.IDLink), y, st, flagAsker(y))
	if err != nil || op == nil {
		t.Fatalf("prepare: %v %v", op, err)
	}
	retarget(t, src, filepath.Join(repo, "b"))
	res, out := runOp(t, op, true)
	if res.Outcome != setup.Failed {
		t.Errorf("outcome %v (%v)\n%s", res.Outcome, res.Err, out)
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".config", "nvim")); err == nil {
		t.Errorf("copied a source that changed after the preview:\n%s", out)
	}
}
