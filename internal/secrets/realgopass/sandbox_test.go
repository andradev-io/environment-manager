package realgopass_test

// The real-gopass test runs only when ENVMGR_TEST_GOPASS=1:
//
//	ENVMGR_TEST_GOPASS=1 go test -count=1 -v ./internal/secrets/realgopass
//
// It uses the gopass found on the caller's PATH, but never the caller's
// environment: every child (gopass, envmgr, the shells) gets an environment
// built from scratch whose homes, config, data, cache, runtime, GnuPG, git and
// temp directories all point into a new temp directory. No GOPASS_*,
// PASSWORD_STORE_*, GPG_* or GNUPG* variable of the caller is passed on. Before
// anything is created, a guard proves gopass reads its config from the
// sandbox. ENVMGR_TEST_GOPASS_KEEP=1 keeps the sandbox and prints how to use it.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	gateVar = "ENVMGR_TEST_GOPASS"
	keepVar = "ENVMGR_TEST_GOPASS_KEEP"
	// Protects the generated age identity of the sandbox; never a real one.
	agePassphrase = "envmgr-test-age-passphrase"
	setupTimeout  = 90 * time.Second
)

// Caller variables on Windows that programs need to run at all; none of them
// can point gopass at a store or a key.
var windowsSystemVars = []string{
	"SystemRoot", "SystemDrive", "windir", "ComSpec", "PATHEXT", "OS",
	"PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS", "ProgramFiles", "ProgramFiles(x86)",
	"ProgramW6432", "CommonProgramFiles", "CommonProgramFiles(x86)", "ProgramData",
}

type sandbox struct {
	root   string
	home   string
	bin    string
	gopass string
	// env is the base environment of every child. It has no age passphrase,
	// so gopass is locked unless a call adds unlocked().
	env []string
	// isolated is set once guard has proven that gopass stays in the sandbox;
	// until then cleanup runs no gopass command.
	isolated bool
	// texts collects every stderr and error text, checked for leaks at the end.
	texts []string
}

type gopassResult struct {
	stdout, stderr string
	exitCode       int
}

// newSandbox skips unless the gate is set, and fails when gopass is missing.
// It returns a sandbox whose isolation the guard has proven, with an empty
// store not yet created.
func newSandbox(t *testing.T) *sandbox {
	t.Helper()
	if os.Getenv(gateVar) != "1" {
		t.Skipf("set %s=1 to run against a real gopass (sandboxed)", gateVar)
	}
	gopass, err := exec.LookPath("gopass")
	if err != nil {
		t.Fatalf("%s=1 but gopass is not on PATH: %v", gateVar, err)
	}
	gopass, err = filepath.Abs(gopass)
	if err != nil {
		t.Fatal(err)
	}
	s := &sandbox{gopass: gopass}
	s.createDirs(t)
	s.env = s.isolatedEnv()
	s.checkEnvIsolated(t)
	s.installFakePinentry(t)
	s.guard(t)
	return s
}

// createDirs makes a new short temp directory (Windows socket and path limits)
// and registers its removal, which fails the test when a process left behind
// still holds it.
func (s *sandbox) createDirs(t *testing.T) {
	t.Helper()
	root, err := os.MkdirTemp("", "egp")
	if err != nil {
		t.Fatal(err)
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		t.Fatal(err)
	}
	s.root, s.home, s.bin = root, filepath.Join(root, "home"), filepath.Join(root, "bin")
	t.Cleanup(func() { s.remove(t) })
	for _, dir := range []string{s.home, s.bin, s.path("roaming"), s.path("local"), s.path("tmp"), s.path("envmgr")} {
		mustMkdir(t, dir, 0o755)
	}
	for _, dir := range []string{s.path("gnupg"), s.path("run"), filepath.Join(s.home, ".gnupg")} {
		mustMkdir(t, dir, 0o700)
	}
	for _, file := range []string{"gitconfig-global", "gitconfig-system", "hosts"} {
		mustWrite(t, s.path(file), "")
	}
}

func (s *sandbox) path(elem ...string) string {
	return filepath.Join(append([]string{s.root}, elem...)...)
}

// isolatedEnv is built from scratch, never from the caller's environment.
func (s *sandbox) isolatedEnv() []string {
	env := []string{
		"PATH=" + strings.Join(s.pathDirs(), string(os.PathListSeparator)),
		"HOME=" + s.home,
		"USERPROFILE=" + s.home,
		"APPDATA=" + s.path("roaming"),
		"LOCALAPPDATA=" + s.path("local"),
		"XDG_CONFIG_HOME=" + filepath.Join(s.home, ".config"),
		"XDG_DATA_HOME=" + filepath.Join(s.home, ".local", "share"),
		"XDG_CACHE_HOME=" + filepath.Join(s.home, ".cache"),
		"XDG_STATE_HOME=" + filepath.Join(s.home, ".local", "state"),
		"XDG_RUNTIME_DIR=" + s.path("run"),
		"GOPASS_HOMEDIR=" + s.home,
		// Not $HOME/.gnupg: that is GnuPG's default homedir, which would use the
		// real per-user agent socket.
		"GNUPGHOME=" + s.path("gnupg"),
		"TMPDIR=" + s.path("tmp"),
		"TEMP=" + s.path("tmp"),
		"TMP=" + s.path("tmp"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + s.path("gitconfig-global"),
		"GIT_CONFIG_SYSTEM=" + s.path("gitconfig-system"),
		"ENVMGR_HOME=" + s.path("envmgr"),
		"ENVMGR_HOSTS_FILE=" + s.path("hosts"),
		"GOPASS_NO_NOTIFY=1",
		"GOPASS_NO_REMINDER=1",
	}
	if runtime.GOOS != "windows" {
		return env
	}
	volume := filepath.VolumeName(s.home)
	env = append(env, "HOMEDRIVE="+volume, "HOMEPATH="+strings.TrimPrefix(s.home, volume))
	for _, name := range windowsSystemVars {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// pathDirs is gopass's folder and the system folders, nothing of the caller's
// PATH (no gpg, no pinentry, no git from elsewhere).
func (s *sandbox) pathDirs() []string {
	dirs := []string{filepath.Dir(s.gopass)}
	if runtime.GOOS != "windows" {
		return append(dirs, "/usr/bin", "/bin")
	}
	system := os.Getenv("SystemRoot")
	return append(dirs, filepath.Join(system, "System32"), system, filepath.Join(system, "System32", "WindowsPowerShell", "v1.0"))
}

// Variables that choose where gopass, GnuPG, git or envmgr keep state. Each
// must be set and point into the sandbox.
var sandboxedVars = []string{
	"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME",
	"XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR", "GOPASS_HOMEDIR", "GNUPGHOME",
	"TMPDIR", "TEMP", "TMP", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "ENVMGR_HOME", "ENVMGR_HOSTS_FILE",
}

var allowedGopassVars = []string{"GOPASS_HOMEDIR", "GOPASS_NO_NOTIFY", "GOPASS_NO_REMINDER"}

// checkEnvIsolated checks the environment the test built, before any process
// starts: a later edit that lets a caller variable through fails here.
func (s *sandbox) checkEnvIsolated(t *testing.T) {
	t.Helper()
	for _, name := range sandboxedVars {
		value, ok := lookup(s.env, name)
		if !ok || !isInside(s.root, value) {
			t.Fatalf("sandbox check: %s=%q is not inside the sandbox %s", name, value, s.root)
		}
	}
	for _, entry := range s.env {
		name, _, _ := strings.Cut(entry, "=")
		if reason := forbiddenVar(name); reason != "" {
			t.Fatalf("sandbox check: %s must not be passed (%s)", name, reason)
		}
	}
}

func forbiddenVar(name string) string {
	upper := strings.ToUpper(name)
	switch {
	case strings.HasPrefix(upper, "GOPASS_") && !slices.Contains(allowedGopassVars, upper):
		return "gopass setting"
	case strings.HasPrefix(upper, "PASSWORD_STORE_"):
		return "password store setting"
	case strings.HasPrefix(upper, "GPG_"), strings.HasPrefix(upper, "GNUPG") && upper != "GNUPGHOME":
		return "GnuPG setting"
	case upper == "DISPLAY" || upper == "WAYLAND_DISPLAY":
		return "would let a pinentry open a window"
	default:
		return ""
	}
}

// installFakePinentry builds the fake pinentry and makes it gopass's pinentry
// for age (gopass reads only $HOME/.gnupg/gpg-agent.conf for this). Any
// passphrase prompt then leaves a marker file and fails at once, instead of
// starting a real pinentry.
func (s *sandbox) installFakePinentry(t *testing.T) {
	t.Helper()
	exe := filepath.Join(s.bin, "fakepinentry"+exeSuffix())
	goBuild(t, exe, "./testdata/fakepinentry")
	mustWrite(t, filepath.Join(s.home, ".gnupg", "gpg-agent.conf"), "pinentry-program "+exe+"\n")
}

func (s *sandbox) pinentryMarker() string { return filepath.Join(s.bin, "pinentry-started") }

func (s *sandbox) pinentryStarted() bool {
	_, err := os.Stat(s.pinentryMarker())
	return err == nil
}

func (s *sandbox) resetPinentryMarker(t *testing.T) {
	t.Helper()
	if err := os.Remove(s.pinentryMarker()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

// guard proves, before anything is created, that gopass reads its config from
// the sandbox: the sandbox config file holds a random marker and gopass must
// print it back. This is a read, so a failing guard has written nothing to the
// caller's gopass config. (Comparing reported store paths would prove nothing:
// gopass prints them as "~/...", whatever "~" is.)
func (s *sandbox) guard(t *testing.T) {
	t.Helper()
	marker := randomHex(t, 16)
	config := filepath.Join(s.home, ".config", "gopass", "config")
	mustMkdir(t, filepath.Dir(config), 0o700)
	mustWrite(t, config, "[envmgrtest]\n\tmarker = "+marker+"\n")

	r := s.run(t, nil, "", "config", "envmgrtest.marker")
	if r.exitCode != 0 || strings.TrimSpace(r.stdout) != marker {
		t.Fatalf("ABORT: gopass does not read its config from the sandbox (exit %d, stderr %q); nothing was created", r.exitCode, r.stderr)
	}
	// Control: the marker must come from GOPASS_HOMEDIR, not from anywhere
	// else gopass might look. Another empty sandbox folder must not show it.
	elsewhere := s.path("guard-control")
	mustMkdir(t, elsewhere, 0o700)
	control := s.run(t, []string{"GOPASS_HOMEDIR=" + elsewhere}, "", "config", "envmgrtest.marker")
	if strings.Contains(control.stdout, marker) {
		t.Fatal("ABORT: gopass found the marker without the sandbox GOPASS_HOMEDIR; the guard proves nothing")
	}
	s.isolated = true
}

// unlocked is the extra environment that gives gopass the sandbox passphrase.
func unlocked() []string { return []string{"GOPASS_AGE_PASSWORD=" + agePassphrase} }

func (s *sandbox) envWith(extra ...string) []string {
	return append(slices.Clip(s.env), extra...)
}

// run runs the real gopass in the sandbox: no terminal, stdin from the given
// text (or the null device), killed after setupTimeout.
func (s *sandbox) run(t *testing.T, extraEnv []string, stdin string, args ...string) gopassResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.gopass, args...)
	cmd.Env = s.envWith(extraEnv...)
	cmd.Dir = s.root
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	detach(cmd)
	err := cmd.Run()
	s.texts = append(s.texts, stderr.String())
	if ctx.Err() != nil {
		t.Fatalf("gopass %s did not finish within %s", strings.Join(args, " "), setupTimeout)
	}
	result := gopassResult{stdout: stdout.String(), stderr: stderr.String()}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		result.exitCode = exitErr.ExitCode()
		return result
	}
	if err != nil {
		t.Fatalf("gopass %s: %v", strings.Join(args, " "), err)
	}
	return result
}

func (s *sandbox) mustRun(t *testing.T, extraEnv []string, stdin string, args ...string) string {
	t.Helper()
	r := s.run(t, extraEnv, stdin, args...)
	if r.exitCode != 0 {
		t.Fatalf("gopass %s: exit %d, stderr %q", strings.Join(args, " "), r.exitCode, r.stderr)
	}
	return r.stdout
}

var ageRecipient = regexp.MustCompile(`age1[0-9a-z]+`)

// createStore generates a passphrase-protected age identity, creates an fs
// (not git) store and inserts the fake entries. It then checks that the store
// holds exactly those entries and that the encrypted files are in the sandbox.
func (s *sandbox) createStore(t *testing.T, entries map[string]string) {
	t.Helper()
	keygen := s.mustRun(t, unlocked(), "", "age", "identities", "keygen")
	recipient := ageRecipient.FindString(keygen)
	if recipient == "" {
		t.Fatalf("no age recipient in the keygen output")
	}
	s.mustRun(t, unlocked(), "", "init", "--crypto", "age", "--storage", "fs", recipient)
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		s.mustRun(t, unlocked(), entries[name], "insert", "-m", "-f", "--", name)
	}
	if agent := strings.TrimSpace(s.mustRun(t, nil, "", "config", "age.agent-enabled")); agent != "false" {
		t.Fatalf("age.agent-enabled is %q; the test expects gopass's default (false), so no age agent is started", agent)
	}
	s.checkStoreContents(t, entries)
}

func (s *sandbox) checkStoreContents(t *testing.T, entries map[string]string) {
	t.Helper()
	listed := strings.Fields(strings.ReplaceAll(s.mustRun(t, nil, "", "ls", "--flat"), " ", "\x00"))
	for i := range listed {
		listed[i] = strings.ReplaceAll(listed[i], "\x00", " ")
	}
	want := slices.Sorted(maps.Keys(entries))
	slices.Sort(listed)
	if !slices.Equal(listed, want) {
		t.Fatalf("gopass ls --flat lists %q, want exactly the sandbox entries %q", listed, want)
	}
	if found := s.countFiles(t, ".age"); found != len(entries) {
		t.Fatalf("%d encrypted .age files inside the sandbox, want %d: the store is not where the test put it", found, len(entries))
	}
}

func (s *sandbox) countFiles(t *testing.T, ext string) int {
	t.Helper()
	count := 0
	err := filepath.WalkDir(s.root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(path) == ext {
			count++
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return count
}

// remove stops an age agent if one runs (none should: age.agent-enabled is
// false), then deletes the sandbox, retrying while Windows still holds files.
func (s *sandbox) remove(t *testing.T) {
	if s.isolated {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		cmd := exec.CommandContext(ctx, s.gopass, "age", "agent", "stop")
		cmd.Env, cmd.Dir = s.env, s.root
		detach(cmd)
		_ = cmd.Run()
		cancel()
	}
	if os.Getenv(keepVar) == "1" && s.env != nil {
		s.printKeepHelp(t)
		return
	}
	var err error
	for attempt := 0; attempt < 10; attempt++ {
		if err = os.RemoveAll(s.root); err == nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Errorf("could not remove the sandbox %s (a process left behind?): %v", s.root, err)
}

func (s *sandbox) printKeepHelp(t *testing.T) {
	envFile := s.path("sandbox.env")
	mustWrite(t, envFile, strings.Join(s.env, "\n")+"\n")
	fmt.Fprintf(os.Stderr, "\nreal-gopass sandbox kept at %s\n"+
		"its complete environment (one NAME=value per line) is in %s;\n"+
		"start children with exactly that environment, add GOPASS_AGE_PASSWORD=%s to unlock,\n"+
		"and delete the folder when done. envmgr was built into %s.\n", s.root, envFile, agePassphrase, s.bin)
}

func lookup(env []string, name string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		key, value, _ := strings.Cut(env[i], "=")
		if strings.EqualFold(key, name) && (runtime.GOOS == "windows" || key == name) {
			return value, true
		}
	}
	return "", false
}

func isInside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsAbs(path) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func goBuild(t *testing.T, out, pkg string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", out, pkg)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", pkg, err, output)
	}
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func mustMkdir(t *testing.T, dir string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(dir, perm); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func randomHex(t *testing.T, n int) string {
	t.Helper()
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(buf)
}

// lines splits output into its non-empty lines, without a trailing CR.
func lines(output string) []string {
	var out []string
	for _, line := range strings.Split(output, "\n") {
		if line = strings.TrimSuffix(line, "\r"); line != "" {
			out = append(out, line)
		}
	}
	return out
}
