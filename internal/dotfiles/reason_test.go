package dotfiles

// Phase E, section 9 of the design note: every failed, refused or kept
// entry of Link and Unlink carries a reason from the closed list, the ops
// and reasons stay within what a parent accepts, and a reason never changes
// a message or what was done.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"testing"
)

// The lists a parent accepts (internal/remote/dotfiles_proto.go: dotfilesOps
// and dotfilesReasons; that package imports this one, so the copy is here and
// the remote side checks its own list against these constants).
var (
	protoOps = []string{
		"linked", "copied", "completed",
		"would-linked", "would-copied", "would-complete",
		"ok", "skipped", "failed",
		"unlinked", "unlinked+restored", "unlinked+would-restore",
		"kept",
		"gone", "gone+restored", "gone+would-restore",
	}
	protoReasons = []string{
		ReasonSymlinkNotPermitted, ReasonChangedSinceChecked, ReasonParentChanged,
		ReasonRefused, ReasonNotInRepository, ReasonNotMadeByEnvmgr,
		ReasonChangedSinceLinked, ReasonCopyKept, ReasonNothingToUndo, ReasonOther,
	}
)

// checkClosed fails unless every op and reason is one a parent accepts and
// every failed, kept or erring action has a reason.
func checkClosed(t *testing.T, acts []Action) {
	t.Helper()
	for _, a := range acts {
		if !slices.Contains(protoOps, a.Op) {
			t.Errorf("%s: op %q is not in the list a parent accepts", a.Item.Dest, a.Op)
		}
		if a.Reason != "" && !slices.Contains(protoReasons, a.Reason) {
			t.Errorf("%s: reason %q is not in the list a parent accepts", a.Item.Dest, a.Reason)
		}
		if (a.Err != nil || a.Op == "failed" || a.Op == "kept") && a.Reason == "" {
			t.Errorf("%s: %s without a reason (%v %q)", a.Item.Dest, a.Op, a.Err, a.Note)
		}
	}
}

// actFor is the action for dest.
func actFor(t *testing.T, acts []Action, dest string) Action {
	t.Helper()
	for _, a := range acts {
		if samePath(a.Item.Dest, dest) {
			return a
		}
	}
	t.Fatalf("no action for %s in %+v", dest, acts)
	return Action{}
}

func TestReasons(t *testing.T) {
	type scenario struct {
		name   string
		run    func(t *testing.T, w world) []Action
		dest   string // relative to the home
		op     string
		reason string
	}
	link := func(links []Link, copyMode bool, applied *Applied, fault func(w world) func(string) error) func(t *testing.T, w world) []Action {
		return func(t *testing.T, w world) []Action {
			t.Helper()
			items, err := w.plan(Manifest{Links: links}, *applied)
			if err != nil {
				t.Fatal(err)
			}
			o := Options{Copy: copyMode}
			if fault != nil {
				o.fault = fault(w)
			}
			return Apply(items, applied, w.opts(o))
		}
	}
	unlink := func(rec func(w world) []AppliedLink, before func(t *testing.T, w world), restore, force bool, fault func(w world) func(string) error) func(t *testing.T, w world) []Action {
		return func(t *testing.T, w world) []Action {
			t.Helper()
			if before != nil {
				before(t, w)
			}
			applied := Applied{Links: rec(w)}
			o := Options{}
			if fault != nil {
				o.fault = fault(w)
			}
			return Unlink(&applied, restore, force, w.opts(o))
		}
	}
	at := func(w world, p string) string { return filepath.Join(w.home, p) }
	mine := func(t *testing.T, w world) { write(t, at(w, ".zshrc"), "# mine") }
	scenarios := []scenario{
		{name: "source not in the repository", dest: "gone", op: "failed", reason: ReasonNotInRepository,
			run: link([]Link{{Src: "nothere", Dest: "~/gone"}}, true, &Applied{}, nil)},
		{name: "refused destination", dest: filepath.Join(".config", "envmgr", "selected.json"), op: "failed", reason: ReasonRefused,
			run: link([]Link{{Src: "sel", Dest: "~/.config/envmgr/selected.json"}}, true, &Applied{}, nil)},
		{name: "changed between the plan and the write", dest: "k1", op: "failed", reason: ReasonChangedSinceChecked,
			run: func(t *testing.T, w world) []Action {
				items, err := w.plan(Manifest{Links: []Link{{Src: "keys", Dest: "~/k1"}}}, Applied{})
				if err != nil {
					t.Fatal(err)
				}
				write(t, at(w, "k1"), "put there meanwhile")
				return Apply(items, &Applied{}, w.opts(Options{Copy: true}))
			}},
		{name: "appeared while copying", dest: "k1", op: "failed", reason: ReasonChangedSinceChecked,
			run: link([]Link{{Src: "keys", Dest: "~/k1"}}, true, &Applied{}, func(w world) func(string) error {
				return func(stage string) error {
					if stage == "copied" {
						os.WriteFile(filepath.Join(w.home, "k1"), []byte("raced"), 0o644)
					}
					return nil
				}
			})},
		{name: "a failure of its own", dest: ".zshrc", op: "failed", reason: ReasonOther,
			run: func(t *testing.T, w world) []Action {
				mine(t, w)
				return link([]Link{{Src: ".zshrc", Dest: "~/.zshrc"}}, true, &Applied{}, func(world) func(string) error {
					return func(stage string) error {
						if stage == "copied" {
							return errors.New("disk full")
						}
						return nil
					}
				})(t, w)
			}},
		{name: "interrupted link whose parent now leads elsewhere", dest: "k1", op: "failed", reason: ReasonParentChanged,
			run: func(t *testing.T, w world) []Action {
				applied := Applied{Links: []AppliedLink{{Dest: at(w, "k1"), Intent: &Intent{Src: filepath.Join(w.repo, "keys"), Mode: "copy", Real: filepath.Join(w.root, "elsewhere", "k1")}}}}
				return link([]Link{{Src: "keys", Dest: "~/k1"}}, true, &applied, nil)(t, w)
			}},
		{name: "unlink: no longer a link", dest: ".zshrc", op: "kept", reason: ReasonChangedSinceLinked,
			run: unlink(func(w world) []AppliedLink {
				return []AppliedLink{{Src: filepath.Join(w.repo, ".zshrc"), Dest: at(w, ".zshrc"), Mode: "symlink"}}
			}, mine, true, true, nil)},
		{name: "unlink: a copy is kept", dest: ".zshrc", op: "kept", reason: ReasonCopyKept,
			run: unlink(func(w world) []AppliedLink {
				return []AppliedLink{{Src: filepath.Join(w.repo, ".zshrc"), Dest: at(w, ".zshrc"), Mode: "copy"}}
			}, mine, true, false, nil)},
		{name: "unlink: not made by envmgr", dest: ".zshrc", op: "kept", reason: ReasonNotMadeByEnvmgr,
			run: unlink(func(w world) []AppliedLink {
				return []AppliedLink{{Dest: at(w, ".zshrc"), Backup: at(w, ".zshrc.envmgr-bak-20260101-000000")}}
			}, mine, true, true, nil)},
		{name: "unlink: parent leads elsewhere", dest: ".zshrc", op: "kept", reason: ReasonParentChanged,
			run: unlink(func(w world) []AppliedLink {
				return []AppliedLink{{Src: filepath.Join(w.repo, ".zshrc"), Dest: at(w, ".zshrc"), Mode: "copy", Real: filepath.Join(w.root, "elsewhere", ".zshrc")}}
			}, mine, true, true, nil)},
		{name: "unlink: a backup name envmgr does not make", dest: ".zshrc", op: "kept", reason: ReasonRefused,
			run: unlink(func(w world) []AppliedLink {
				return []AppliedLink{{Src: filepath.Join(w.repo, ".zshrc"), Dest: at(w, ".zshrc"), Mode: "copy", Backup: filepath.Join(w.ssh, "authorized_keys")}}
			}, mine, true, true, nil)},
		{name: "unlink: refused destination", dest: filepath.Join(".config", "envmgr", "selected.json"), op: "kept", reason: ReasonRefused,
			run: unlink(func(w world) []AppliedLink {
				return []AppliedLink{{Src: filepath.Join(w.repo, "sel"), Dest: filepath.Join(w.envmgr, "selected.json"), Mode: "copy"}}
			}, nil, true, true, nil)},
		{name: "unlink: an interrupted link left nothing", dest: "k1", op: "gone", reason: ReasonNothingToUndo,
			run: unlink(func(w world) []AppliedLink {
				return []AppliedLink{{Dest: at(w, "k1"), Intent: &Intent{Src: filepath.Join(w.repo, "keys"), Mode: "copy"}}}
			}, nil, true, true, nil)},
		{name: "unlink: something took the place before the restore", dest: ".zshrc", op: "unlinked", reason: ReasonChangedSinceChecked,
			run: func(t *testing.T, w world) []Action {
				mine(t, w)
				var applied Applied
				if a := link([]Link{{Src: ".zshrc", Dest: "~/.zshrc"}}, true, &applied, nil)(t, w)[0]; a.Err != nil || a.Backup == "" {
					t.Fatalf("link: %+v", a)
				}
				return Unlink(&applied, true, true, w.opts(Options{fault: func(stage string) error {
					if stage == "unlink-restore" {
						write(t, at(w, ".zshrc"), "raced")
					}
					return nil
				}}))
			}},
	}
	seen := map[string]bool{}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			w := newWorld(t)
			acts := sc.run(t, w)
			checkClosed(t, acts)
			a := actFor(t, acts, filepath.Join(w.home, sc.dest))
			if a.Op != sc.op || a.Reason != sc.reason {
				t.Fatalf("got op %q reason %q (%v %q), want %q %q", a.Op, a.Reason, a.Err, a.Note, sc.op, sc.reason)
			}
			seen[sc.reason] = true
		})
	}
	for _, r := range protoReasons {
		if r != ReasonSymlinkNotPermitted && !seen[r] {
			t.Errorf("no scenario gives %s", r)
		}
	}
}

// Successful actions carry no reason; a dry run neither.
func TestReasonsNotOnSuccess(t *testing.T) {
	w := newWorld(t)
	write(t, filepath.Join(w.home, ".zshrc"), "# mine")
	m := Manifest{Links: []Link{{Src: ".zshrc", Dest: "~/.zshrc"}, {Src: "keys", Dest: "~/k1"}}}
	var applied Applied
	items, err := w.plan(m, applied)
	if err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		acts := Apply(items, &applied, w.opts(Options{Copy: true, DryRun: dry}))
		checkClosed(t, acts)
		for _, a := range acts {
			if a.Err != nil || a.Reason != "" {
				t.Fatalf("dry %v: %+v", dry, a)
			}
		}
	}
	acts := Unlink(&applied, true, true, w.opts(Options{}))
	checkClosed(t, acts)
	for _, a := range acts {
		if a.Err != nil || a.Reason != "" || (a.Op != "unlinked" && a.Op != "unlinked+restored") {
			t.Fatalf("unlink: %+v", a)
		}
	}
}

// A reason adds nothing to the message and errors.Is still sees through it.
func TestReasonedErrorKeepsMessage(t *testing.T) {
	inner := fmt.Errorf("wrapped: %w", fs.ErrExist)
	err := withReason(ReasonRefused, inner)
	if err.Error() != inner.Error() || !errors.Is(err, fs.ErrExist) || reasonOf(err, ReasonOther) != ReasonRefused {
		t.Fatalf("%v", err)
	}
	if reasonOf(fmt.Errorf("outer: %w", err), ReasonOther) != ReasonRefused {
		t.Fatal("a wrapped reason was lost")
	}
	if reasonOf(inner, ReasonOther) != ReasonOther || withReason(ReasonRefused, nil) != nil {
		t.Fatal("defaults")
	}
}

// symlinkReason names the system's refusal to make symlinks and nothing
// else: ERROR_PRIVILEGE_NOT_HELD on Windows, EPERM elsewhere (also a file
// system without symlinks). A folder the user may not write to (EACCES,
// ERROR_ACCESS_DENIED, both matching fs.ErrPermission) is other: there a
// symlink is not what is refused.
func TestSymlinkReason(t *testing.T) {
	link := func(err error) error { return &os.LinkError{Op: "symlink", Old: "a", New: "b", Err: err} }
	const (
		privilegeNotHeld = syscall.Errno(1314) // ERROR_PRIVILEGE_NOT_HELD
		accessDenied     = syscall.Errno(5)    // ERROR_ACCESS_DENIED
	)
	for _, tc := range []struct {
		goos string
		err  error
		want string
	}{
		{"windows", link(privilegeNotHeld), ReasonSymlinkNotPermitted},
		{"windows", fmt.Errorf("wrapped: %w", link(privilegeNotHeld)), ReasonSymlinkNotPermitted},
		{"windows", link(accessDenied), ReasonOther},
		{"windows", link(syscall.EACCES), ReasonOther},
		{"windows", link(syscall.EPERM), ReasonOther},
		{"windows", fs.ErrPermission, ReasonOther},
		{"linux", link(syscall.EPERM), ReasonSymlinkNotPermitted},
		{"darwin", fmt.Errorf("wrapped: %w", link(syscall.EPERM)), ReasonSymlinkNotPermitted},
		{"linux", link(syscall.EACCES), ReasonOther},
		{"freebsd", link(syscall.EACCES), ReasonOther},
		{"linux", link(privilegeNotHeld), ReasonOther},
		{"linux", fs.ErrPermission, ReasonOther},
	} {
		if r := symlinkReasonOn(tc.goos, tc.err); r != tc.want {
			t.Errorf("%s, %v: %s, want %s", tc.goos, tc.err, r, tc.want)
		}
	}
	for _, goos := range []string{"windows", "linux"} {
		for _, err := range []error{nil, fs.ErrExist, link(fs.ErrNotExist), errors.New("x")} {
			if r := symlinkReasonOn(goos, err); r != ReasonOther {
				t.Errorf("%s, %v: %s", goos, err, r)
			}
		}
	}
	// this system's own errors
	notPermitted, denied := link(syscall.EPERM), link(syscall.EACCES)
	if runtime.GOOS == "windows" {
		notPermitted, denied = link(privilegeNotHeld), link(accessDenied)
	}
	if r := symlinkReason(notPermitted); r != ReasonSymlinkNotPermitted {
		t.Errorf("%v: %s", notPermitted, r)
	}
	if r := symlinkReason(denied); r != ReasonOther {
		t.Errorf("%v: %s", denied, r)
	}
}

// Where this machine cannot make symlinks, a link run says so with its
// reason; where it can, the link is made.
func TestSymlinkNotPermittedReason(t *testing.T) {
	w := newWorld(t)
	var applied Applied
	items, err := w.plan(Manifest{Links: []Link{{Src: "keys", Dest: "~/k1"}}}, applied)
	if err != nil {
		t.Fatal(err)
	}
	a := Apply(items, &applied, w.opts(Options{}))[0]
	checkClosed(t, []Action{a})
	probe := filepath.Join(t.TempDir(), "l")
	if os.Symlink(filepath.Join(w.repo, "keys"), probe) == nil {
		if a.Err != nil {
			t.Fatalf("link: %+v", a)
		}
		return
	}
	if a.Op != "failed" || a.Reason != ReasonSymlinkNotPermitted {
		t.Fatalf("got %+v", a)
	}
}
