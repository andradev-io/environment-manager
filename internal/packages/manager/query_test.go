package manager

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
)

// hr returns a winget HRESULT the way Go reports it on 64-bit Windows (a
// large positive int) and the way a 32-bit int holds it (negative).
func hr(u uint32) (positive, negative int) {
	v := uint64(u)
	return int(v), int(int32(u))
}

type presenceRow struct {
	name   string
	m      pkgid.Manager
	ans    fakeAnswer
	want   Presence
	person bool // the error must match ErrNeedsPerson
}

func presenceRows() []presenceRow {
	ok, okNeg := hr(wingetNoApplicationsFound)
	agree, _ := hr(wingetPackageAgreements)
	_, srcAgreeNeg := hr(wingetSourceAgreements)
	other, _ := hr(0x8A150010)
	wingetTable := "Name      Id                       Version Source\n-------------------------------------------------\nripgrep   BurntSushi.ripgrep.MSVC  14.1.0  winget\n"
	return []presenceRow{
		// apt: dpkg-query
		{"installed", pkgid.Apt, answer(0, "ripgrep installed\n"), Installed, false},
		{"installed two archs", pkgid.Apt, answer(0, "ripgrep installed\nripgrep installed\n"), Installed, false},
		{"not-installed", pkgid.Apt, answer(0, "ripgrep not-installed\n"), NotInstalled, false},
		{"config-files", pkgid.Apt, answer(0, "ripgrep config-files\n"), NotInstalled, false},
		{"half-installed", pkgid.Apt, answer(0, "ripgrep half-installed\n"), PresenceUnknown, false},
		{"unpacked", pkgid.Apt, answer(0, "ripgrep unpacked\n"), PresenceUnknown, false},
		{"one arch only", pkgid.Apt, answer(0, "ripgrep installed\nripgrep not-installed\n"), PresenceUnknown, false},
		{"other name", pkgid.Apt, answer(0, "ripgrep-all installed\n"), PresenceUnknown, false},
		{"no status", pkgid.Apt, answer(0, "ripgrep\n"), PresenceUnknown, false},
		{"exit 0 empty", pkgid.Apt, answer(0, ""), PresenceUnknown, false},
		{"not found", pkgid.Apt, answerErr(1, "", "dpkg-query: no packages found matching ripgrep\n"), NotInstalled, false},
		{"exit 1 silent", pkgid.Apt, answer(1, ""), PresenceUnknown, false},
		{"exit 1 other error", pkgid.Apt, answerErr(1, "", "dpkg-query: error: parsing file '/var/lib/dpkg/status'\n"), PresenceUnknown, false},
		{"exit 1 not found and more", pkgid.Apt, answerErr(1, "", "dpkg-query: no packages found matching ripgrep\ndpkg-query: warning: x\n"), PresenceUnknown, false},
		{"exit 1 not found for another name", pkgid.Apt, answerErr(1, "", "dpkg-query: no packages found matching ripgrep-all\n"), PresenceUnknown, false},
		{"exit 1 output", pkgid.Apt, answerErr(1, "ripgrep installed\n", "dpkg-query: no packages found matching ripgrep\n"), PresenceUnknown, false},
		{"exit 2", pkgid.Apt, answer(2, ""), PresenceUnknown, false},
		{"overflow", pkgid.Apt, overflow(1, ""), PresenceUnknown, false},
		{"runner error", pkgid.Apt, runnerError(errors.New("boom")), PresenceUnknown, false},

		// dnf: rpm
		{"installed", pkgid.Dnf, answer(0, "ripgrep\n"), Installed, false},
		{"installed literal newline", pkgid.Dnf, answer(0, `ripgrep\n`), Installed, false},
		{"installed twice", pkgid.Dnf, answer(0, "ripgrep\nripgrep\n"), Installed, false},
		{"other name", pkgid.Dnf, answer(0, "ripgrep-all\n"), PresenceUnknown, false},
		{"exit 0 empty", pkgid.Dnf, answer(0, ""), PresenceUnknown, false},
		{"not installed", pkgid.Dnf, answer(1, "package ripgrep is not installed\n"), NotInstalled, false},
		{"not installed, database error", pkgid.Dnf, answerErr(1, "package ripgrep is not installed\n", "error: rpmdb: damaged header\n"), PresenceUnknown, false},
		{"exit 1 empty", pkgid.Dnf, answer(1, ""), PresenceUnknown, false},
		{"exit 1 other", pkgid.Dnf, answer(1, "error: cannot open Packages database\n"), PresenceUnknown, false},
		{"exit 2", pkgid.Dnf, answer(2, ""), PresenceUnknown, false},
		{"overflow", pkgid.Dnf, overflow(1, "package ripgrep is not installed\n"), PresenceUnknown, false},
		{"runner error", pkgid.Dnf, runnerError(context.DeadlineExceeded), PresenceUnknown, false},

		// pacman -Qq: the whole list of installed names
		{"listed", pkgid.Pacman, answer(0, "bash\nripgrep\nzstd\n"), Installed, false},
		{"not listed", pkgid.Pacman, answer(0, "bash\nripgrep-all\nzstd\n"), NotInstalled, false},
		{"provider only", pkgid.Pacman, answer(0, "bash\nripgrep-git\n"), NotInstalled, false},
		{"empty list", pkgid.Pacman, answer(0, ""), PresenceUnknown, false},
		{"not a list", pkgid.Pacman, answer(0, "bash 5.2\nripgrep 14.1.0-1\n"), PresenceUnknown, false},
		{"exit 1 silent", pkgid.Pacman, answer(1, ""), PresenceUnknown, false},
		{"exit 1 not found text", pkgid.Pacman, answerErr(1, "", "error: package 'ripgrep' was not found\n"), PresenceUnknown, false},
		{"exit 2", pkgid.Pacman, answer(2, ""), PresenceUnknown, false},
		{"overflow", pkgid.Pacman, overflow(0, "bash\n"), PresenceUnknown, false},
		{"stderr overflow", pkgid.Pacman, answerErr(0, "bash\nripgrep\n", strings.Repeat("x", maxQueryStderr+1)), PresenceUnknown, false},
		{"runner error", pkgid.Pacman, runnerError(errors.New("boom")), PresenceUnknown, false},
		// "not installed" needs a clean listing and nothing on stderr
		{"exit 0 database error", pkgid.Pacman, answerErr(0, "bash\nzstd\n", "error: could not open file /var/lib/pacman/local/ripgrep-14.1.0-1/desc: No such file or directory\n"), PresenceUnknown, false},
		{"exit 0 config warning", pkgid.Pacman, answerErr(0, "bash\nzstd\n", "warning: config file /etc/pacman.conf, line 5: directive 'X' in section 'options' not recognized.\n"), PresenceUnknown, false},
		{"listed despite stderr", pkgid.Pacman, answerErr(0, "bash\nripgrep\n", "error: could not open file /var/lib/pacman/local/x/desc\n"), Installed, false},
		{"warning line in list", pkgid.Pacman, answer(0, "bash\nWarning:\nzstd\n"), PresenceUnknown, false},
		{"arrow line in list", pkgid.Pacman, answer(0, "==>\nbash\n"), PresenceUnknown, false},
		{"upper-case line", pkgid.Pacman, answer(0, "Bash\nzstd\n"), PresenceUnknown, false},

		// brew list --formula|--cask -1: the whole list
		{"listed", pkgid.Brew, answer(0, "bat\nripgrep\n"), Installed, false},
		{"not listed", pkgid.Brew, answer(0, "bat\nripgrep-all\n"), NotInstalled, false},
		{"nothing installed", pkgid.Brew, answer(0, ""), NotInstalled, false},
		{"warning on stderr", pkgid.Brew, answerErr(0, "bat\n", "Warning: something\n"), NotInstalled, false},
		{"not a list", pkgid.Brew, answer(0, "ripgrep 14.1.0\n"), PresenceUnknown, false},
		{"exit 1 silent", pkgid.Brew, answer(1, ""), PresenceUnknown, false},
		{"exit 1 error", pkgid.Brew, answerErr(1, "", "Error: Permission denied\n"), PresenceUnknown, false},
		{"overflow", pkgid.Brew, overflow(0, ""), PresenceUnknown, false},
		{"listed", pkgid.BrewCask, answer(0, "firefox\n"), Installed, false},
		{"not listed", pkgid.BrewCask, answer(0, "iterm2\n"), NotInstalled, false},
		{"exit 1 silent", pkgid.BrewCask, answer(1, ""), PresenceUnknown, false},
		{"exit 3", pkgid.BrewCask, answer(3, ""), PresenceUnknown, false},
		// brew's warnings are accepted, errors on stderr are not
		{"exit 0 error on stderr", pkgid.Brew, answerErr(0, "bat\n", "Error: Permission denied @ dir_initialize - /opt/homebrew/Cellar\n"), PresenceUnknown, false},
		{"warning with an error", pkgid.Brew, answerErr(0, "bat\n", "Warning: something\nError: Permission denied\n"), PresenceUnknown, false},
		{"warning naming a read error", pkgid.Brew, answerErr(0, "bat\n", "Warning: could not read /opt/homebrew/Cellar/x\n"), PresenceUnknown, false},
		{"multi-line warning", pkgid.Brew, answerErr(0, "bat\n", "Warning: You are using macOS 26.\nWe do not provide support for this pre-release version.\n"), NotInstalled, false},
		{"stderr not a warning", pkgid.Brew, answerErr(0, "bat\n", "/usr/lib/ruby/3.3.0/x.rb:1: warning: constant X is deprecated\n"), PresenceUnknown, false},
		{"warning line on stdout", pkgid.Brew, answer(0, "bat\nWarning:\n"), PresenceUnknown, false},
		{"arrow line on stdout", pkgid.Brew, answer(0, "==>\nbat\n"), PresenceUnknown, false},
		{"listed despite error", pkgid.Brew, answerErr(0, "ripgrep\n", "Error: x\n"), Installed, false},
		{"exit 0 error on stderr", pkgid.BrewCask, answerErr(0, "iterm2\n", "Error: Permission denied @ dir_initialize - /opt/homebrew/Caskroom\n"), PresenceUnknown, false},

		// winget list
		{"installed", pkgid.Winget, answer(0, wingetTable), Installed, false},
		{"installed other case", pkgid.Winget, answer(0, strings.ToLower(wingetTable)), Installed, false},
		{"progress characters", pkgid.Winget, answer(0, "\r-\r\b\\\r  \rBurntSushi.ripgrep.MSVC\n"), Installed, false},
		{"truncated id", pkgid.Winget, answer(0, "ripgrep  BurntSushi.ripgrep.M…  14.1.0\n"), PresenceUnknown, false},
		{"exit 0 empty", pkgid.Winget, answer(0, ""), PresenceUnknown, false},
		{"no apps found", pkgid.Winget, answer(ok, "No installed package found matching input criteria.\n"), NotInstalled, false},
		{"no apps found 32-bit", pkgid.Winget, answer(okNeg, ""), NotInstalled, false},
		{"package agreements", pkgid.Winget, answer(agree, ""), PresenceUnknown, true},
		{"source agreements 32-bit", pkgid.Winget, answer(srcAgreeNeg, ""), PresenceUnknown, true},
		{"other hresult", pkgid.Winget, answer(other, ""), PresenceUnknown, false},
		{"exit 1", pkgid.Winget, answer(1, ""), PresenceUnknown, false},
		{"overflow", pkgid.Winget, overflow(ok, ""), PresenceUnknown, false},
		{"runner error", pkgid.Winget, runnerError(errors.New("boom")), PresenceUnknown, false},

		// nix profile list --json
		{"v3 installed", pkgid.Nix, answer(0, `{"elements":{"ripgrep":{"active":true,"attrPath":"legacyPackages.x86_64-linux.ripgrep","originalUrl":"flake:nixpkgs"}},"version":3}`), Installed, false},
		{"v2 installed", pkgid.Nix, answer(0, `{"elements":[{"active":true,"attrPath":"legacyPackages.aarch64-darwin.ripgrep"}],"version":2}`), Installed, false},
		{"packages attr", pkgid.Nix, answer(0, `{"elements":{"rg":{"active":true,"attrPath":"packages.x86_64-linux.ripgrep"}},"version":3}`), Installed, false},
		{"v3 other", pkgid.Nix, answer(0, `{"elements":{"fd":{"active":true,"attrPath":"legacyPackages.x86_64-linux.fd"}},"version":3}`), NotInstalled, false},
		{"v3 empty", pkgid.Nix, answer(0, `{"elements":{},"version":3}`), NotInstalled, false},
		{"prefix only", pkgid.Nix, answer(0, `{"elements":{"x":{"active":true,"attrPath":"legacyPackages.x86_64-linux.ripgrep-all"}},"version":3}`), NotInstalled, false},
		{"no system", pkgid.Nix, answer(0, `{"elements":{"x":{"active":true,"attrPath":"legacyPackages.ripgrep"}},"version":3}`), NotInstalled, false},
		{"inactive", pkgid.Nix, answer(0, `{"elements":{"ripgrep":{"active":false,"attrPath":"legacyPackages.x86_64-linux.ripgrep"}},"version":3}`), PresenceUnknown, false},
		{"version 1", pkgid.Nix, answer(0, `{"elements":[],"version":1}`), PresenceUnknown, false},
		{"no version", pkgid.Nix, answer(0, `{"elements":[]}`), PresenceUnknown, false},
		{"null elements", pkgid.Nix, answer(0, `{"elements":null,"version":3}`), PresenceUnknown, false},
		{"v3 as list", pkgid.Nix, answer(0, `{"elements":[],"version":3}`), PresenceUnknown, false},
		{"two values", pkgid.Nix, answer(0, `{"elements":{},"version":3}{"elements":{},"version":3}`), PresenceUnknown, false},
		{"not json", pkgid.Nix, answer(0, "Name: ripgrep\n"), PresenceUnknown, false},
		{"exit 1", pkgid.Nix, answer(1, `{"elements":{},"version":3}`), PresenceUnknown, false},
		{"overflow", pkgid.Nix, overflow(0, `{"elements":{},"version":3}`), PresenceUnknown, false},
		{"v2 element without attrPath", pkgid.Nix, answer(0, `{"elements":[{"active":true,"storePaths":["/nix/store/x-ripgrep-14.1.0"]}],"version":2}`), PresenceUnknown, false},
		{"v2 null attrPath", pkgid.Nix, answer(0, `{"elements":[{"active":true,"attrPath":null}],"version":2}`), PresenceUnknown, false},
		{"v3 element without attrPath", pkgid.Nix, answer(0, `{"elements":{"ripgrep":{"active":true,"storePaths":["/nix/store/x"]}},"version":3}`), PresenceUnknown, false},
		{"other store-path elements", pkgid.Nix, answer(0, `{"elements":{"bash-interactive":{"active":true,"storePaths":["/nix/store/abc-bash-interactive-5.3p20"]},"curl":{"active":true,"storePaths":["/nix/store/abc-curl-8.23.0-bin"]},"fd-find":{"active":true,"storePaths":["/nix/store/abc-fdupes-2.4.0"]}},"version":3}`), NotInstalled, false},
		{"other store path in v2", pkgid.Nix, answer(0, `{"elements":[{"active":true,"storePaths":["/nix/store/abc-nss-cacert-3.131.1"]}],"version":2}`), NotInstalled, false},
		{"store-path variant", pkgid.Nix, answer(0, `{"elements":{"x":{"active":true,"storePaths":["/nix/store/abc-ripgrep-all-0.10.9"]}},"version":3}`), PresenceUnknown, false},
		{"element name alike", pkgid.Nix, answer(0, `{"elements":{"ripgrep-1":{"active":true,"storePaths":["/nix/store/abc-source"]}},"version":3}`), PresenceUnknown, false},
		{"one store path alike", pkgid.Nix, answer(0, `{"elements":{"x":{"active":true,"storePaths":["/nix/store/abc-man-db-2.13.1","/nix/store/abc-ripgrep-14.1.0"]}},"version":3}`), PresenceUnknown, false},
		{"unreadable store path", pkgid.Nix, answer(0, `{"elements":{"x":{"active":true,"storePaths":["/opt/thing"]}},"version":3}`), PresenceUnknown, false},
		{"empty store paths", pkgid.Nix, answer(0, `{"elements":{"x":{"active":true,"storePaths":[]}},"version":3}`), PresenceUnknown, false},
		{"v2 unnamed and listed", pkgid.Nix, answer(0, `{"elements":[{"active":true},{"active":true,"attrPath":"legacyPackages.x86_64-linux.ripgrep"}],"version":2}`), Installed, false},
		{"error on stderr", pkgid.Nix, answerErr(0, `{"elements":{},"version":3}`, "error: could not read profile\n"), PresenceUnknown, false},
		{"warning on stderr", pkgid.Nix, answerErr(0, `{"elements":{},"version":3}`, "warning: unknown setting 'foo'\n"), NotInstalled, false},
		{"stderr not a warning", pkgid.Nix, answerErr(0, `{"elements":{},"version":3}`, "something happened\n"), PresenceUnknown, false},

		// flatpak list --columns=application: the whole list
		{"listed", pkgid.Flatpak, answer(0, "org.freedesktop.Platform\norg.mozilla.firefox\n"), Installed, false},
		{"listed under a header", pkgid.Flatpak, answer(0, "Application ID\norg.mozilla.firefox\n"), Installed, false},
		{"not listed", pkgid.Flatpak, answer(0, "org.mozilla.firefox.Locale\n"), NotInstalled, false},
		{"nothing installed", pkgid.Flatpak, answer(0, ""), NotInstalled, false},
		{"not a list", pkgid.Flatpak, answer(0, "ID: org.mozilla.firefox\n"), PresenceUnknown, false},
		{"exit 1 silent", pkgid.Flatpak, answer(1, ""), PresenceUnknown, false},
		{"exit 1 error", pkgid.Flatpak, answerErr(1, "", "error: Unable to open system installation\n"), PresenceUnknown, false},
		{"overflow", pkgid.Flatpak, overflow(0, ""), PresenceUnknown, false},
		{"only the header", pkgid.Flatpak, answer(0, "Application ID\n"), PresenceUnknown, false},
		{"header not first", pkgid.Flatpak, answer(0, "org.gnome.Platform\nApplication ID\n"), PresenceUnknown, false},
		{"not an id", pkgid.Flatpak, answer(0, "org.gnome.Platform\nfirefox\n"), PresenceUnknown, false},
		{"exit 0 error on stderr", pkgid.Flatpak, answerErr(0, "org.gnome.Platform\n", "error: Unable to open system installation\n"), PresenceUnknown, false},
		{"XDG_DATA_DIRS note", pkgid.Flatpak, answerErr(0, "org.gnome.Platform\n", "Note that the directories \n\n'/var/lib/flatpak/exports/share'\n'/home/u/.local/share/flatpak/exports/share'\n\nare not in the search path set by the XDG_DATA_DIRS environment variable, so\napplications installed by Flatpak may not appear on your desktop until the\nsession is restarted.\n"), NotInstalled, false},
		{"listed despite error", pkgid.Flatpak, answerErr(0, "org.mozilla.firefox\n", "error: x\n"), Installed, false},
	}
}

// TestInstalledRows: every row of the section 3.2 table, with a fake runner.
func TestInstalledRows(t *testing.T) {
	for _, row := range presenceRows() {
		t.Run(string(row.m)+"/"+row.name, func(t *testing.T) {
			r := newRunner(t, row.ans)
			got, err := driver(t, row.m).Installed(context.Background(), testQuery(row.m, r, nil), infos[row.m], sources[row.m])
			checkPresence(t, got, err, row.want)
			if row.person != errors.Is(err, ErrNeedsPerson) {
				t.Errorf("needs a person = %v, want %v (%v)", errors.Is(err, ErrNeedsPerson), row.person, err)
			}
			if len(r.calls) != 1 {
				t.Fatalf("%d queries, want 1", len(r.calls))
			}
			checkSpec(t, row.m, r, 0, testQuery(row.m, r, nil))
		})
	}
}

func checkPresence(t *testing.T, got Presence, err error, want Presence) {
	t.Helper()
	if got != want {
		t.Fatalf("presence %s, want %s (err %v)", got, want, err)
	}
	if (got == PresenceUnknown) != (err != nil) {
		t.Fatalf("presence %s with error %v: unknown must come with an error, and only unknown", got, err)
	}
	if err != nil && !errors.Is(err, ErrUnknown) {
		t.Fatalf("error %v does not match ErrUnknown", err)
	}
	if err != nil && errors.Is(err, ErrNotFound) {
		t.Fatalf("a presence error %v matches ErrNotFound", err)
	}
}

// checkSpec: a query runs an absolute program with the 30 s limit, stdin
// closed (nil), output not passed through, the caller's directory and a
// non-nil environment; the root managers' tools get RootQueryEnv and nothing
// of the user's.
func checkSpec(t *testing.T, m pkgid.Manager, r *fakeRunner, i int, q Query) {
	t.Helper()
	s, limit := r.calls[i], r.limits[i]
	if limit != QueryLimit || QueryLimit.Seconds() != 30 {
		t.Errorf("limit %v", limit)
	}
	if s.Stdin != nil || s.Stdout != nil {
		t.Errorf("stdin/stdout set: %v %v", s.Stdin, s.Stdout)
	}
	if _, ok := s.Stderr.(*stderrBuffer); !ok {
		t.Errorf("stderr %T is not envmgr's bounded capture", s.Stderr)
	}
	if s.Dir != q.Dir {
		t.Errorf("dir %q, want %q", s.Dir, q.Dir)
	}
	if s.Env == nil {
		t.Errorf("nil environment")
	}
	switch m {
	case pkgid.Apt, pkgid.Dnf, pkgid.Pacman:
		if strings.Join(s.Env, "\n") != strings.Join(RootQueryEnv(), "\n") {
			t.Errorf("root query env %q", s.Env)
		}
		fixed := map[string]bool{DpkgQueryPath: true, AptCachePath: true, RpmPath: true, DnfPath: true, PacmanPath: true}
		if !fixed[s.Path] {
			t.Errorf("root query program %q is not a fixed path", s.Path)
		}
	case pkgid.Winget, pkgid.Choco:
		if strings.Join(s.Env, "\n") != strings.Join(q.Env, "\n") {
			t.Errorf("windows env %q, want the caller's %q", s.Env, q.Env)
		}
		if s.Path != infos[m].Path {
			t.Errorf("program %q", s.Path)
		}
	default:
		if s.Path != infos[m].Path {
			t.Errorf("program %q", s.Path)
		}
		for _, kv := range s.Env {
			if strings.HasPrefix(kv, "LANG=") || strings.HasPrefix(kv, "LC_MESSAGES=") {
				t.Errorf("locale variable %q kept", kv)
			}
		}
		if s.Env[len(s.Env)-1] != "LC_ALL=C" || !contains(s.Env, "HOME=/home/ana") {
			t.Errorf("user env %q", s.Env)
		}
	}
	for _, a := range s.Args {
		if a == "" || !cleanPathText(a) {
			t.Errorf("argument %q is empty or holds control characters", a)
		}
	}
}

// TestQueryArgsCarryTheIDOnce: the id is exactly one argument of every query
// that names it (after "--" where the tool takes it); the listings (nix,
// pacman -Qq, brew list, flatpak list, choco --version) name none.
func TestQueryArgsCarryTheIDOnce(t *testing.T) {
	listing := func(args []string) bool {
		switch strings.Join(args, " ") {
		case "-Qq", "list --formula -1", "list --cask -1", "list --columns=application", "--version":
			return true
		}
		return false
	}
	for _, m := range pkgid.All() {
		if m == pkgid.Scoop {
			continue
		}
		r := newRunner(t, answer(0, ""), answer(0, ""), answer(0, ""))
		if m == pkgid.Choco {
			r = newRunner(t, answer(0, "2.2.2\n"), answer(0, ""))
		}
		d := driver(t, m)
		q := testQuery(m, r, &fakeProbe{t: t})
		d.Installed(context.Background(), q, infos[m], sources[m])
		if d.PreflightRequired() {
			d.Available(context.Background(), q, infos[m], sources[m])
		}
		for i, s := range r.calls {
			n := 0
			for j, a := range s.Args {
				if a == sources[m].ID {
					n++
					if j > 0 && s.Args[j-1] != "--" && (m == pkgid.Apt || m == pkgid.Dnf || m == pkgid.Pacman || m == pkgid.Flatpak) {
						t.Errorf("%s query %d: id not after --: %q", m, i, s.Args)
					}
				}
			}
			if m == pkgid.Nix || listing(s.Args) {
				if n != 0 {
					t.Errorf("%s query %d: listing names the id: %q", m, i, s.Args)
				}
				continue
			}
			if n != 1 {
				t.Errorf("%s query %d: id appears %d times in %q", m, i, n, s.Args)
			}
		}
	}
}

func TestScoopInstalledReadsFiles(t *testing.T) {
	user := `C:\Users\ana\scoop\apps\ripgrep`
	global := `C:\ProgramData\scoop\apps\ripgrep`
	complete := func(app string) map[string]bool {
		return map[string]bool{app: true, app + `\current`: true, app + `\current\scoop-manifest.json`: false}
	}
	older := map[string]bool{user: true, user + `\current`: true, user + `\current\manifest.json`: false}
	merge := func(ms ...map[string]bool) map[string]bool {
		out := map[string]bool{}
		for _, m := range ms {
			for k, v := range m {
				out[k] = v
			}
		}
		return out
	}
	cases := []struct {
		name  string
		files map[string]bool
		errs  map[string]error
		env   []string
		want  Presence
	}{
		{"user install", complete(user), nil, nil, Installed},
		{"global install", complete(global), nil, nil, Installed},
		{"both", merge(complete(user), complete(global)), nil, nil, Installed},
		{"neither", nil, nil, nil, NotInstalled},
		{"no current", map[string]bool{user: true}, nil, nil, PresenceUnknown},
		{"current is a file", map[string]bool{user: true, user + `\current`: false}, nil, nil, PresenceUnknown},
		{"no manifest", map[string]bool{user: true, user + `\current`: true}, nil, nil, PresenceUnknown},
		{"manifest is a folder", map[string]bool{user: true, user + `\current`: true, user + `\current\scoop-manifest.json`: true}, nil, nil, PresenceUnknown},
		{"older scoop's manifest name", older, nil, nil, Installed},
		{"older manifest is a folder", map[string]bool{user: true, user + `\current`: true, user + `\current\manifest.json`: true}, nil, nil, PresenceUnknown},
		{"new manifest is a folder, old one is a file", merge(older, map[string]bool{user + `\current\scoop-manifest.json`: true}), nil, nil, PresenceUnknown},
		{"new manifest unreadable, old one is a file", older, map[string]error{user + `\current\scoop-manifest.json`: fs.ErrPermission}, nil, PresenceUnknown},
		{"install record without a manifest", map[string]bool{user: true, user + `\current`: true, user + `\current\scoop-install.json`: false}, nil, nil, PresenceUnknown},
		{"app is a file", map[string]bool{user: false}, nil, nil, PresenceUnknown},
		{"permission error", nil, map[string]error{global: fs.ErrPermission}, nil, PresenceUnknown},
		{"broken user, complete global", merge(map[string]bool{user: true}, complete(global)), nil, nil, Installed},
		{"SCOOP_GLOBAL", complete(`D:\scoopglobal\apps\ripgrep`), nil, []string{`SCOOP_GLOBAL=D:\scoopglobal`}, Installed},
		{"scoop_global lower case", complete(`D:\g\apps\ripgrep`), nil, []string{`scoop_global=D:\g\`}, Installed},
		{"SCOOP_GLOBAL on a share", nil, nil, []string{`SCOOP_GLOBAL=\\server\share\scoop`}, PresenceUnknown},
		{"ProgramData relative", nil, nil, []string{`ProgramData=ProgramData`}, PresenceUnknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &fakeProbe{t: t, files: c.files, errs: c.errs}
			q := testQuery(pkgid.Scoop, nil, p)
			q.Env = append(q.Env, c.env...)
			got, err := driver(t, pkgid.Scoop).Installed(context.Background(), q, infos[pkgid.Scoop], sources[pkgid.Scoop])
			checkPresence(t, got, err, c.want)
			for _, s := range p.stats {
				if !strings.HasPrefix(s, `C:\`) && !strings.HasPrefix(s, `D:\`) {
					t.Errorf("looked at %q", s)
				}
			}
		})
	}
	// No file access, a scoop.ps1 elsewhere, a cancelled context.
	q := testQuery(pkgid.Scoop, nil, nil)
	if got, err := driver(t, pkgid.Scoop).Installed(context.Background(), q, infos[pkgid.Scoop], sources[pkgid.Scoop]); got != PresenceUnknown || !errors.Is(err, ErrUnknown) {
		t.Errorf("no files: %s %v", got, err)
	}
	info := infos[pkgid.Scoop]
	info.Path = `C:\tools\scoop.ps1`
	q.Files = &fakeProbe{t: t}
	if got, err := driver(t, pkgid.Scoop).Installed(context.Background(), q, info, sources[pkgid.Scoop]); got != PresenceUnknown || err == nil {
		t.Errorf("unknown root: %s %v", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := driver(t, pkgid.Scoop).Installed(ctx, q, infos[pkgid.Scoop], sources[pkgid.Scoop]); got != PresenceUnknown || !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %s %v", got, err)
	}
	// A bucket that is no longer added does not stop the presence query.
	s := catalog.Source{ID: "ripgrep", Bucket: "versions"}
	q.Files = &fakeProbe{t: t, files: complete(user)}
	if got, err := driver(t, pkgid.Scoop).Installed(context.Background(), q, infos[pkgid.Scoop], s); got != Installed {
		t.Errorf("bucket not added: %s %v", got, err)
	}
}

func TestChocoInstalledNeedsThePackageFolder(t *testing.T) {
	lib := `C:\ProgramData\chocolatey\lib\ripgrep`
	v2 := answer(0, "2.2.2\n")
	cases := []struct {
		name  string
		list  fakeAnswer
		files map[string]bool
		errs  map[string]error
		want  Presence
	}{
		{"installed", answer(0, "ripgrep|14.1.0\n"), map[string]bool{lib: true}, nil, Installed},
		{"other case", answer(0, "RipGrep|14.1.0\r\n"), map[string]bool{lib: true}, nil, Installed},
		{"listed, no folder", answer(0, "ripgrep|14.1.0\n"), nil, nil, PresenceUnknown},
		{"listed, folder is a file", answer(0, "ripgrep|14.1.0\n"), map[string]bool{lib: false}, nil, PresenceUnknown},
		{"listed, folder unreadable", answer(0, "ripgrep|14.1.0\n"), nil, map[string]error{lib: fs.ErrPermission}, PresenceUnknown},
		{"nothing, no folder", answer(0, ""), nil, nil, NotInstalled},
		{"nothing, enhanced exit code, no folder", answer(2, ""), nil, nil, NotInstalled},
		{"nothing, but a folder", answer(0, ""), map[string]bool{lib: true}, nil, PresenceUnknown},
		{"nothing, folder unreadable", answer(0, ""), nil, map[string]error{lib: fs.ErrPermission}, PresenceUnknown},
		{"exit 2 with output", answer(2, "ripgrep|14.1.0\n"), map[string]bool{lib: true}, nil, PresenceUnknown},
		{"warning line", answer(0, "Chocolatey detected you are not running from an elevated command shell\nripgrep|14.1.0\n"), map[string]bool{lib: true}, nil, PresenceUnknown},
		{"other package", answer(0, "ripgrep-all|1.0\n"), map[string]bool{lib: true}, nil, PresenceUnknown},
		{"no version", answer(0, "ripgrep|\n"), map[string]bool{lib: true}, nil, PresenceUnknown},
		{"two bars", answer(0, "ripgrep|1|2\n"), map[string]bool{lib: true}, nil, PresenceUnknown},
		{"exit 1", answer(1, ""), nil, nil, PresenceUnknown},
		{"exit -1", answer(-1, ""), nil, nil, PresenceUnknown},
		{"overflow", overflow(0, ""), nil, nil, PresenceUnknown},
		{"runner error", runnerError(errors.New("boom")), nil, nil, PresenceUnknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRunner(t, v2, c.list)
			q := testQuery(pkgid.Choco, r, &fakeProbe{t: t, files: c.files, errs: c.errs})
			got, err := driver(t, pkgid.Choco).Installed(context.Background(), q, infos[pkgid.Choco], sources[pkgid.Choco])
			checkPresence(t, got, err, c.want)
			if len(r.calls) != 2 || strings.Join(r.calls[0].Args, " ") != "--version" {
				t.Fatalf("calls %d, first %q", len(r.calls), r.calls[0].Args)
			}
			checkSpec(t, pkgid.Choco, r, 0, q)
			checkSpec(t, pkgid.Choco, r, 1, q)
		})
	}
}

// TestChocoOlderThan2IsUnusable: before 2.0, "choco list" reads a remote
// source, so a choco 1.x is refused after "choco --version" and its list is
// never run (no network, no answer about the source).
func TestChocoOlderThan2IsUnusable(t *testing.T) {
	cases := []struct {
		name     string
		version  fakeAnswer
		unusable bool
		listRuns bool
	}{
		{"1.4.0", answer(0, "1.4.0\n"), true, false},
		{"0.12.1", answer(0, "0.12.1\r\n"), true, false},
		{"2.0.0-beta", answer(0, "2.0.0-beta\n"), false, true},
		{"10.1.0", answer(0, "10.1.0\n"), false, true},
		{"no version", answer(0, ""), false, false},
		{"not a version", answer(0, "Chocolatey v2.2.2\n"), false, false},
		{"two lines", answer(0, "2.2.2\n2.2.2\n"), false, false},
		{"major only", answer(0, "2\n"), false, false},
		{"exit 1", answer(1, "2.2.2\n"), false, false},
		{"overflow", overflow(0, "2.2.2\n"), false, false},
		{"runner error", runnerError(errors.New("boom")), false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRunner(t, c.version, answer(0, ""))
			q := testQuery(pkgid.Choco, r, &fakeProbe{t: t})
			got, err := driver(t, pkgid.Choco).Installed(context.Background(), q, infos[pkgid.Choco], sources[pkgid.Choco])
			if c.listRuns {
				checkPresence(t, got, err, NotInstalled)
				if len(r.calls) != 2 {
					t.Fatalf("%d calls", len(r.calls))
				}
				return
			}
			checkPresence(t, got, err, PresenceUnknown)
			if errors.Is(err, ErrManagerUnusable) != c.unusable {
				t.Errorf("unusable = %v, want %v (%v)", errors.Is(err, ErrManagerUnusable), c.unusable, err)
			}
			if len(r.calls) != 1 {
				t.Errorf("%d programs started; the list must not run", len(r.calls))
			}
		})
	}
	// Without file access nothing runs at all.
	r := newRunner(t)
	got, err := driver(t, pkgid.Choco).Installed(context.Background(), testQuery(pkgid.Choco, r, nil), infos[pkgid.Choco], sources[pkgid.Choco])
	if got != PresenceUnknown || err == nil || len(r.calls) != 0 {
		t.Errorf("no files: %s %v, %d calls", got, err, len(r.calls))
	}
}

type availRow struct {
	name string
	m    pkgid.Manager
	id   string
	ans  fakeAnswer
	want error // nil: available; else ErrNotFound or ErrUnknown
}

func availRows() []availRow {
	return []availRow{
		// apt-cache pkgnames: prefix matches, an exact line is needed.
		{"exact line", pkgid.Apt, "ripgrep", answer(0, "ripgrep-all\nripgrep\n"), nil},
		{"prefix only", pkgid.Apt, "ripgrep", answer(0, "ripgrep-all\n"), ErrNotFound},
		{"empty lists", pkgid.Apt, "ripgrep", answer(0, ""), ErrNotFound},
		{"regex-like id with '.'", pkgid.Apt, "lib.foo", answer(0, "lib.foo2\nlib.foo-dev\n"), ErrNotFound},
		{"regex-like id, exact", pkgid.Apt, "lib.foo", answer(0, "lib.foo\n"), nil},
		{"case differs", pkgid.Apt, "ripgrep", answer(0, "RIPGREP\n"), ErrNotFound},
		{"exit 100", pkgid.Apt, "ripgrep", answer(100, "ripgrep\n"), ErrUnknown},
		{"overflow", pkgid.Apt, "ripgrep", overflow(0, "ripgrep\n"), ErrUnknown},
		{"runner error", pkgid.Apt, "ripgrep", runnerError(errors.New("boom")), ErrUnknown},

		// dnf repoquery
		{"exact", pkgid.Dnf, "ripgrep", answer(0, "ripgrep\n"), nil},
		{"exact, two versions, literal newlines", pkgid.Dnf, "ripgrep", answer(0, `ripgrep\nripgrep\n`), nil},
		{"provides-only match", pkgid.Dnf, "ripgrep", answer(0, "ripgrep-bin\n"), ErrUnknown},
		{"exact and a provider", pkgid.Dnf, "ripgrep", answer(0, "ripgrep\nrg-tools\n"), ErrUnknown},
		{"version spec", pkgid.Dnf, "ripgrep-14.1.0", answer(0, "ripgrep\n"), ErrUnknown},
		{"group-like name", pkgid.Dnf, "development-tools", answer(0, ""), ErrNotFound},
		{"empty", pkgid.Dnf, "ripgrep", answer(0, ""), ErrNotFound},
		{"exit 1", pkgid.Dnf, "ripgrep", answer(1, "ripgrep\n"), ErrUnknown},
		{"overflow", pkgid.Dnf, "ripgrep", overflow(0, "ripgrep\n"), ErrUnknown},
		{"runner error", pkgid.Dnf, "ripgrep", runnerError(errors.New("boom")), ErrUnknown},

		// pacman -Si
		{"exact", pkgid.Pacman, "ripgrep", answer(0, "Repository      : extra\nName            : ripgrep\nVersion         : 14.1.0-1\n"), nil},
		{"two repos", pkgid.Pacman, "ripgrep", answer(0, "Name : ripgrep\n\nName : ripgrep\n"), nil},
		{"group name", pkgid.Pacman, "base-devel", answerErr(1, "", "error: package 'base-devel' was not found\n"), ErrNotFound},
		{"exit 1 silent", pkgid.Pacman, "ripgrep", answer(1, ""), ErrUnknown},
		{"exit 1 other error", pkgid.Pacman, "ripgrep", answerErr(1, "", "error: failed to init transaction (unable to lock database)\n"), ErrUnknown},
		{"not found for another name", pkgid.Pacman, "ripgrep", answerErr(1, "", "error: package 'ripgrep-all' was not found\n"), ErrUnknown},
		{"group members printed", pkgid.Pacman, "base-devel", answer(0, "Name : autoconf\nName : automake\n"), ErrUnknown},
		{"provides-only match", pkgid.Pacman, "ripgrep", answer(0, "Name : ripgrep-git\nProvides : ripgrep\n"), ErrUnknown},
		{"no name line", pkgid.Pacman, "ripgrep", answer(0, "Version : 1\n"), ErrUnknown},
		{"empty exit 0", pkgid.Pacman, "ripgrep", answer(0, ""), ErrUnknown},
		{"exit 1 output", pkgid.Pacman, "ripgrep", answer(1, "Name : ripgrep\n"), ErrUnknown},
		{"exit 2", pkgid.Pacman, "ripgrep", answer(2, ""), ErrUnknown},
		{"overflow", pkgid.Pacman, "ripgrep", overflow(0, "Name : ripgrep\n"), ErrUnknown},
		{"runner error", pkgid.Pacman, "ripgrep", runnerError(errors.New("boom")), ErrUnknown},
	}
}

// TestAvailableRows: the preflights of section 3.4 and their refusals.
func TestAvailableRows(t *testing.T) {
	for _, row := range availRows() {
		t.Run(string(row.m)+"/"+row.name, func(t *testing.T) {
			r := newRunner(t, row.ans)
			q := testQuery(row.m, r, nil)
			ok, err := driver(t, row.m).Available(context.Background(), q, infos[row.m], catalog.Source{ID: row.id})
			if row.want == nil {
				if !ok || err != nil {
					t.Fatalf("Available = %v, %v; want true", ok, err)
				}
			} else {
				if ok || err == nil {
					t.Fatalf("Available = %v, %v; want false with an error", ok, err)
				}
				if !errors.Is(err, row.want) {
					t.Fatalf("error %v does not match %v", err, row.want)
				}
				other := ErrUnknown
				if row.want == ErrUnknown {
					other = ErrNotFound
				}
				if errors.Is(err, other) {
					t.Fatalf("error %v matches both ErrNotFound and ErrUnknown", err)
				}
			}
			if len(r.calls) != 1 {
				t.Fatalf("%d queries", len(r.calls))
			}
			checkSpec(t, row.m, r, 0, q)
		})
	}
}

func TestNotFoundHints(t *testing.T) {
	for m, hint := range map[pkgid.Manager]string{pkgid.Apt: "--refresh", pkgid.Pacman: "pacman -Syu", pkgid.Dnf: "makecache"} {
		empty := answer(0, "")
		if m == pkgid.Pacman {
			empty = answerErr(1, "", "error: package 'ripgrep' was not found\n")
		}
		_, err := driver(t, m).Available(context.Background(), testQuery(m, newRunner(t, empty), nil), infos[m], sources[m])
		if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), hint) {
			t.Errorf("%s: %v, want a hint with %q", m, err, hint)
		}
	}
}

// TestPreflightFlags: apt, dnf and pacman need a preflight (proven in every
// build: TestPreflightsProvenInNormalBuilds); the others need none.
func TestPreflightFlags(t *testing.T) {
	need := map[pkgid.Manager]bool{pkgid.Apt: true, pkgid.Dnf: true, pkgid.Pacman: true}
	for _, m := range pkgid.All() {
		d := driver(t, m)
		if d.PreflightRequired() != need[m] {
			t.Errorf("%s PreflightRequired = %v", m, d.PreflightRequired())
		}
		if !need[m] {
			if !d.PreflightProven() {
				t.Errorf("%s: no preflight, but not proven", m)
			}
			r := newRunner(t)
			ok, err := d.Available(context.Background(), testQuery(m, r, nil), infos[m], sources[m])
			if ok || !errors.Is(err, ErrNoPreflight) || len(r.calls) != 0 {
				t.Errorf("%s Available = %v, %v (%d calls)", m, ok, err, len(r.calls))
			}
		}
	}
}

// TestQueryRefusesBadInput: a bad Query, manager info or source starts
// nothing and is unknown (matching ErrUnsafe or ErrUnavailable too).
func TestQueryRefusesBadInput(t *testing.T) {
	type mutate func(m pkgid.Manager, q *Query, info *platform.ManagerInfo, s *catalog.Source)
	cases := map[string]mutate{
		"nil runner": func(m pkgid.Manager, q *Query, _ *platform.ManagerInfo, _ *catalog.Source) {
			if m != pkgid.Scoop {
				q.Runner = nil
			} else {
				q.Env = nil
			}
		},
		"nil env":        func(_ pkgid.Manager, q *Query, _ *platform.ManagerInfo, _ *catalog.Source) { q.Env = nil },
		"empty dir":      func(_ pkgid.Manager, q *Query, _ *platform.ManagerInfo, _ *catalog.Source) { q.Dir = "" },
		"relative dir":   func(_ pkgid.Manager, q *Query, _ *platform.ManagerInfo, _ *catalog.Source) { q.Dir = "tmp" },
		"dotdot dir":     func(_ pkgid.Manager, q *Query, _ *platform.ManagerInfo, _ *catalog.Source) { q.Dir += `/../x` },
		"control in dir": func(_ pkgid.Manager, q *Query, _ *platform.ManagerInfo, _ *catalog.Source) { q.Dir += "\x1b" },
		"other OS dir": func(m pkgid.Manager, q *Query, _ *platform.ManagerInfo, _ *catalog.Source) {
			if isWindowsManager(m) {
				q.Dir = unixDir
			} else {
				q.Dir = windowsDir
			}
		},
		"not usable":    func(_ pkgid.Manager, _ *Query, i *platform.ManagerInfo, _ *catalog.Source) { i.Usable = false },
		"other manager": func(m pkgid.Manager, _ *Query, i *platform.ManagerInfo, _ *catalog.Source) { i.Manager = "zypper" },
		"denied id":     func(m pkgid.Manager, _ *Query, _ *platform.ManagerInfo, s *catalog.Source) { s.ID = "gopass" },
		"option id":     func(_ pkgid.Manager, _ *Query, _ *platform.ManagerInfo, s *catalog.Source) { s.ID = "-h" },
		"requires": func(_ pkgid.Manager, _ *Query, _ *platform.ManagerInfo, s *catalog.Source) {
			s.Requires = []string{"x"}
		},
		"relative path": func(_ pkgid.Manager, _ *Query, i *platform.ManagerInfo, _ *catalog.Source) { i.Path = "tool" },
	}
	for name, mut := range cases {
		for _, m := range pkgid.All() {
			q := testQuery(m, nil, &fakeProbe{t: t})
			r := newRunner(t)
			if q.Runner == nil {
				q.Runner = r
			}
			info, s := infos[m], sources[m]
			if name == "denied id" && m != pkgid.Apt {
				continue // gopass is denied for apt only
			}
			mut(m, &q, &info, &s)
			d := driver(t, m)
			got, err := d.Installed(context.Background(), q, info, s)
			if got != PresenceUnknown || !errors.Is(err, ErrUnknown) {
				t.Errorf("%s %s: Installed = %s, %v", name, m, got, err)
			}
			if name != "nil env" && name != "nil runner" && name != "empty dir" && name != "relative dir" && name != "dotdot dir" && name != "control in dir" && name != "other OS dir" {
				if !errors.Is(err, ErrUnsafe) && !errors.Is(err, ErrUnavailable) {
					t.Errorf("%s %s: %v matches neither ErrUnsafe nor ErrUnavailable", name, m, err)
				}
			}
			if d.PreflightRequired() {
				if ok, err := d.Available(context.Background(), q, info, s); ok || !errors.Is(err, ErrUnknown) {
					t.Errorf("%s %s: Available = %v, %v", name, m, ok, err)
				}
			}
			if len(r.calls) != 0 {
				t.Errorf("%s %s: %d programs started", name, m, len(r.calls))
			}
		}
	}
}

// TestRootQueriesUseFixedPaths: apt, dnf, pacman and choco answer only from
// their fixed paths; a detected path elsewhere is refused before anything
// runs.
func TestRootQueriesUseFixedPaths(t *testing.T) {
	for m, p := range map[pkgid.Manager]string{
		pkgid.Apt:    "/usr/local/bin/apt-get",
		pkgid.Dnf:    "/home/ana/bin/dnf",
		pkgid.Pacman: "/usr/games/pacman",
		pkgid.Choco:  `C:\Users\ana\bin\choco.exe`,
	} {
		info := infos[m]
		info.Path = p
		r := newRunner(t)
		d := driver(t, m)
		q := testQuery(m, r, &fakeProbe{t: t})
		if got, err := d.Installed(context.Background(), q, info, sources[m]); got != PresenceUnknown || !errors.Is(err, ErrUnsafe) {
			t.Errorf("%s at %s: %s %v", m, p, got, err)
		}
		if ok, err := d.Available(context.Background(), q, info, sources[m]); ok || err == nil {
			t.Errorf("%s at %s: Available %v %v", m, p, ok, err)
		}
		if len(r.calls) != 0 {
			t.Errorf("%s: started %d programs", m, len(r.calls))
		}
	}
}

// TestAptSuffixRefused (S5): the apt driver itself refuses ids ending in
// '-' or '+', in Install and in both queries, whatever pkgid says.
func TestAptSuffixRefused(t *testing.T) {
	for _, id := range []string{"foo-", "foo+", "g++-"} {
		if err := checkAptSuffix(id); !errors.Is(err, ErrUnsafe) {
			t.Errorf("checkAptSuffix(%q) = %v", id, err)
		}
		if _, err := driver(t, pkgid.Apt).Install(infos[pkgid.Apt], catalog.Source{ID: id}, Mode{}); !errors.Is(err, ErrUnsafe) {
			t.Errorf("Install %q: %v", id, err)
		}
		r := newRunner(t)
		q := testQuery(pkgid.Apt, r, nil)
		if _, err := driver(t, pkgid.Apt).Installed(context.Background(), q, infos[pkgid.Apt], catalog.Source{ID: id}); !errors.Is(err, ErrUnsafe) {
			t.Errorf("Installed %q: %v", id, err)
		}
		if _, err := driver(t, pkgid.Apt).Available(context.Background(), q, infos[pkgid.Apt], catalog.Source{ID: id}); !errors.Is(err, ErrUnsafe) {
			t.Errorf("Available %q: %v", id, err)
		}
		if len(r.calls) != 0 {
			t.Errorf("%q: programs started", id)
		}
	}
	for _, id := range []string{"g++", "libstdc++6", "foo-bar", "c++-mode"} {
		if strings.HasSuffix(id, "+") {
			if checkAptSuffix(id) == nil {
				t.Errorf("%q passed", id)
			}
			continue
		}
		if err := checkAptSuffix(id); err != nil {
			t.Errorf("%q: %v", id, err)
		}
	}
}

// TestRunnerErrorKeepsCause: an interrupted query is unknown and still says
// why (context.Canceled), so the engine can report an interrupt.
func TestRunnerErrorKeepsCause(t *testing.T) {
	for _, m := range pkgid.All() {
		if m == pkgid.Scoop {
			continue
		}
		r := newRunner(t, runnerError(context.Canceled))
		got, err := driver(t, m).Installed(context.Background(), testQuery(m, r, &fakeProbe{t: t}), infos[m], sources[m])
		if got != PresenceUnknown || !errors.Is(err, context.Canceled) || !errors.Is(err, ErrUnknown) {
			t.Errorf("%s: %s %v", m, got, err)
		}
	}
}

// TestUserEnvDoesNotChangeCaller: the environment handed to a query is a new
// slice; the caller's is unchanged.
func TestUserEnvDoesNotChangeCaller(t *testing.T) {
	env := append([]string(nil), unixEnv...)
	got := unixUserEnv(env)
	got[0] = "changed"
	if strings.Join(env, "\n") != strings.Join(unixEnv, "\n") {
		t.Fatalf("caller env changed: %q", env)
	}
	if e := unixUserEnv([]string{}); e == nil || len(e) != 1 {
		t.Fatalf("empty env: %q", e)
	}
	if e := windowsEnv([]string{}); e == nil {
		t.Fatal("nil windows env")
	}
	_ = proc.Spec{}
}
