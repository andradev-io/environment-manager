package realgopass_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secrets"
)

// Fake entries of the sandbox store. Values contain spaces, UTF-8, shell
// quoting characters and, for a field, newlines.
var storeEntries = map[string]string{
	"work/api/dev":         "fake-api-pw  with spaces\nusername: alice-fake-user\n",
	"work/utf8":            "fäke-pw-€-κλειδί\n",
	"work/quoted":          "fake-'sq' \"dq\" $HOME `bt` ; & | ‘curly’ %PATH% \\ end\n",
	"work/yaml":            "fake-yaml-pw\n---\ncert: |\n  fake-line1\n  fake-line2\n",
	"work/with space/ünï":  "fake-pw-path-space\n",
	"work/nopw":            "\nonly: fake-only-key\n",
	"work/api/dev/subnote": "fake-sub-pw\n",
}

// The profile variables and what each must resolve to.
var profileSecrets = []struct {
	name  string
	ref   profile.SecretRef
	value string
}{
	{"API_KEY", gopassRef("work/api/dev", ""), "fake-api-pw  with spaces"},
	{"DB_USER", gopassRef("work/api/dev", "username"), "alice-fake-user"},
	{"UTF8", gopassRef("work/utf8", ""), "fäke-pw-€-κλειδί"},
	{"QUOTED", gopassRef("work/quoted", ""), "fake-'sq' \"dq\" $HOME `bt` ; & | ‘curly’ %PATH% \\ end"},
	{"CERT", gopassRef("work/yaml", "cert"), "fake-line1\nfake-line2\n"},
	{"SPACED", gopassRef("work/with space/ünï", ""), "fake-pw-path-space"},
}

// Every fake secret text; none may appear in any stderr or error.
var fakeValues = []string{
	"fake-api-pw", "alice-fake-user", "fäke-pw", "fake-'sq'", "fake-yaml-pw", "fake-line1",
	"fake-line2", "fake-pw-path-space", "fake-only-key", "fake-sub-pw",
}

const (
	helperVar       = "ENVMGR_REALGOPASS_HELPER"
	helperMarkerVar = "ENVMGR_REALGOPASS_HELPER_MARKER"
	checkNamesVar   = "CHECK_NAMES"
	literalURL      = "https://dev.invalid"
	// A never-prompt read must fail well before the 10 s command limit.
	lockedLimit = 9 * time.Second
)

func gopassRef(path, field string) profile.SecretRef {
	return profile.SecretRef{Provider: profile.ProviderGopass, Path: path, Field: field}
}

func TestMain(m *testing.M) {
	if os.Getenv(helperVar) == "1" {
		os.Exit(runHelper())
	}
	os.Exit(m.Run())
}

// runHelper is the command started by `envmgr run` in the test: it reports,
// by name only, every variable whose value differs from WANT_<name>.
func runHelper() int {
	if err := os.WriteFile(os.Getenv(helperMarkerVar), []byte("started"), 0o600); err != nil {
		fmt.Println("no-marker")
	}
	for _, name := range strings.Fields(os.Getenv(checkNamesVar)) {
		if os.Getenv(name) != os.Getenv("WANT_"+name) {
			fmt.Println("mismatch-" + name)
		}
	}
	fmt.Println("done")
	return 0
}

// TestRealGopass proves that a profile resolves gopass secrets on this OS,
// through the provider and through the envmgr binary, with a real gopass.
func TestRealGopass(t *testing.T) {
	s := newSandbox(t)
	t.Logf("%s on %s/%s", strings.TrimSpace(s.mustRun(t, nil, "", "--version")), runtime.GOOS, runtime.GOARCH)
	s.createStore(t, storeEntries)

	t.Run("provider", func(t *testing.T) { testProvider(t, s) })
	t.Run("envmgr", func(t *testing.T) { testEnvmgr(t, s) })

	s.assertNoLeak(t)
}

func testProvider(t *testing.T, s *sandbox) {
	t.Run("never-prompt with the passphrase reads every value", func(t *testing.T) {
		s.assertReadsAll(t, secrets.Options{Mode: secrets.NeverPrompt, Env: s.envWith(unlocked()...)})
	})
	t.Run("interactive with the passphrase reads every value", func(t *testing.T) {
		var stderr bytes.Buffer
		s.assertReadsAll(t, secrets.Options{Mode: secrets.Interactive, Env: s.envWith(unlocked()...), Stderr: &stderr})
		s.texts = append(s.texts, stderr.String())
	})
	t.Run("missing path", func(t *testing.T) {
		s.assertRefError(t, "X", gopassRef("work/nope", ""), secrets.ErrPathNotFound)
	})
	t.Run("folder path", func(t *testing.T) {
		s.assertRefError(t, "X", gopassRef("work/with space", ""), secrets.ErrPathNotFound)
	})
	t.Run("several missing paths in one error", func(t *testing.T) {
		refs := map[string]profile.SecretRef{"A": gopassRef("work/nope", ""), "B": gopassRef("work/with space", ""), "C": gopassRef("work/utf8", "")}
		values, err := secrets.NewGopass().Read(context.Background(), refs, secrets.Options{Env: s.envWith(unlocked()...)})
		s.recordErr(err)
		var batchErr *secrets.Error
		if values != nil || !errors.Is(err, secrets.ErrPathNotFound) || !errors.As(err, &batchErr) || len(batchErr.Refs) != 2 {
			t.Fatalf("Read = %v, %v; want one ErrPathNotFound naming A and B", values, err)
		}
	})
	t.Run("missing field", func(t *testing.T) {
		err := s.assertRefError(t, "X", gopassRef("work/api/dev", "nofield"), secrets.ErrFieldNotFound)
		assertNoPromptAdvice(t, err)
	})
	t.Run("empty password line", func(t *testing.T) {
		err := s.assertRefError(t, "X", gopassRef("work/nopw", ""), secrets.ErrNoPassword)
		assertNoPromptAdvice(t, err)
	})
	t.Run("entry that is also a folder is a secret", func(t *testing.T) {
		values := s.read(t, map[string]profile.SecretRef{"SUB": gopassRef("work/api/dev/subnote", "")}, s.envWith(unlocked()...))
		if values["SUB"] != "fake-sub-pw" {
			t.Fatal("work/api/dev/subnote did not read its own password")
		}
	})
	t.Run("Missing lists only absent paths and folders", func(t *testing.T) {
		got, err := secrets.NewGopass().Missing(context.Background(), []string{"work/api/dev", "work/nope", "work/with space", "work/nope"}, secrets.Options{Env: s.env})
		if err != nil || !slices.Equal(got, []string{"work/nope", "work/with space"}) {
			t.Fatalf("Missing = %q, %v", got, err)
		}
	})
	t.Run("locked never-prompt fails fast without prompting", func(t *testing.T) {
		s.assertPinentryWouldPrompt(t)
		s.resetPinentryMarker(t)
		start := time.Now()
		_, err := secrets.NewGopass().Read(context.Background(), map[string]profile.SecretRef{"API_KEY": gopassRef("work/api/dev", "")}, secrets.Options{Env: s.env})
		elapsed := time.Since(start)
		s.recordErr(err)
		if !errors.Is(err, secrets.ErrDecrypt) || !secrets.PromptMayHelp(err) || !strings.Contains(err.Error(), "without prompting") {
			t.Fatalf("locked read: %v; want ErrDecrypt with the never-prompt hint", err)
		}
		if msg := err.Error(); strings.Contains(msg, "identity did not match") || len(msg) > 250 {
			t.Fatalf("locked read: %q should be short and quote nothing of gopass", msg)
		}
		assertFast(t, elapsed)
		if s.pinentryStarted() {
			t.Fatal("a never-prompt read started the pinentry")
		}
	})
}

func (s *sandbox) assertReadsAll(t *testing.T, opts secrets.Options) {
	t.Helper()
	refs := map[string]profile.SecretRef{}
	for _, ps := range profileSecrets {
		refs[ps.name] = ps.ref
	}
	s.resetPinentryMarker(t)
	values, err := secrets.NewGopass().Read(context.Background(), refs, opts)
	s.recordErr(err)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	for _, ps := range profileSecrets {
		if values[ps.name] != ps.value {
			t.Errorf("%s (%s) = %q, want %q", ps.name, ps.ref.Describe(), values[ps.name], ps.value)
		}
	}
	if s.pinentryStarted() {
		t.Fatal("a read with the passphrase started the pinentry")
	}
}

func (s *sandbox) read(t *testing.T, refs map[string]profile.SecretRef, env []string) map[string]string {
	t.Helper()
	values, err := secrets.NewGopass().Read(context.Background(), refs, secrets.Options{Env: env})
	s.recordErr(err)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return values
}

func (s *sandbox) assertRefError(t *testing.T, name string, ref profile.SecretRef, want error) error {
	t.Helper()
	values, err := secrets.NewGopass().Read(context.Background(), map[string]profile.SecretRef{name: ref}, secrets.Options{Env: s.envWith(unlocked()...)})
	s.recordErr(err)
	var refErr *secrets.RefError
	if values != nil || !errors.Is(err, want) || !errors.As(err, &refErr) || refErr.Var != name || refErr.Ref.Path != ref.Path {
		t.Fatalf("Read(%s) = %v, %v; want %v for %s", ref.Describe(), values, err, want, name)
	}
	return err
}

// assertNoPromptAdvice: a failure a passphrase cannot fix must not say so.
func assertNoPromptAdvice(t *testing.T, err error) {
	t.Helper()
	if secrets.PromptMayHelp(err) || strings.Contains(err.Error(), "passphrase") || strings.Contains(err.Error(), "prompting") {
		t.Fatalf("%v: a missing field or password is not a locked key", err)
	}
}

// assertPinentryWouldPrompt shows that a locked read without envmgr's
// never-prompt settings does start the (fake) pinentry, so "no pinentry
// started" later means something.
func (s *sandbox) assertPinentryWouldPrompt(t *testing.T) {
	t.Helper()
	s.resetPinentryMarker(t)
	r := s.run(t, nil, "", "show", "--nosync", "--nofuzzysearch", "--alsoclip=false", "-o", "--", "work/api/dev")
	if r.exitCode == 0 {
		t.Fatal("gopass read a locked entry without a passphrase")
	}
	if !s.pinentryStarted() {
		t.Fatalf("control failed: a plain locked read did not start the configured pinentry (exit %d, stderr %q), so the no-prompt check would prove nothing", r.exitCode, r.stderr)
	}
}

func (s *sandbox) recordErr(err error) {
	if err == nil {
		return
	}
	s.texts = append(s.texts, err.Error())
	var refErr *secrets.RefError
	if errors.As(err, &refErr) {
		s.texts = append(s.texts, refErr.Detail)
	}
	var plain *secrets.Error
	if errors.As(err, &plain) {
		s.texts = append(s.texts, plain.Detail)
	}
}

func (s *sandbox) assertNoLeak(t *testing.T) {
	t.Helper()
	for _, text := range s.texts {
		for i, value := range fakeValues {
			if strings.Contains(text, value) {
				t.Errorf("fake secret value #%d appeared in stderr or an error: %q", i, text)
			}
		}
	}
}

func assertFast(t *testing.T, elapsed time.Duration) {
	t.Helper()
	if elapsed > lockedLimit {
		t.Fatalf("took %s; a never-prompt failure must be fast", elapsed)
	}
}

type envmgrResult struct {
	stdout, stderr string
	exitCode       int
	elapsed        time.Duration
}

func testEnvmgr(t *testing.T, s *sandbox) {
	envmgr := filepath.Join(s.bin, "envmgr"+exeSuffix())
	goBuild(t, envmgr, "github.com/andradev-io/environment-manager")

	t.Run("secrets ref saves references without decrypting", func(t *testing.T) {
		for _, ps := range profileSecrets {
			args := []string{"secrets", "ref", "dev", ps.name, ps.ref.Path}
			if ps.ref.Field != "" {
				args = append(args, "--field", ps.ref.Field)
			}
			r := s.envmgr(t, envmgr, nil, args...)
			if r.exitCode != 0 || r.stdout != "" || strings.Contains(r.stderr, "warning") {
				t.Fatalf("envmgr %s: exit %d, stdout %q, stderr %q", strings.Join(args, " "), r.exitCode, r.stdout, r.stderr)
			}
		}
		if r := s.envmgr(t, envmgr, nil, "set", "dev", "URL", literalURL); r.exitCode != 0 {
			t.Fatalf("set: %q", r.stderr)
		}
	})
	t.Run("secrets ref warns about a missing path or a folder and saves", func(t *testing.T) {
		for profileName, path := range map[string]string{"missing": "work/nope", "folder": "work/with space"} {
			r := s.envmgr(t, envmgr, nil, "secrets", "ref", profileName, "API_KEY", path)
			if r.exitCode != 0 || !strings.Contains(r.stderr, "no secret at") {
				t.Fatalf("secrets ref %s: exit %d, stderr %q", path, r.exitCode, r.stderr)
			}
		}
	})
	t.Run("profile show lists references and reveals nothing", func(t *testing.T) {
		r := s.envmgr(t, envmgr, nil, "profile", "show", "dev", "--reveal")
		if r.exitCode != 0 || !strings.Contains(r.stdout, "API_KEY -> gopass work/api/dev") || !strings.Contains(r.stdout, literalURL) {
			t.Fatalf("profile show: exit %d, stdout %q, stderr %q", r.exitCode, r.stdout, r.stderr)
		}
		s.texts = append(s.texts, r.stdout)
	})
	t.Run("use in a real shell activates and deactivate restores", func(t *testing.T) {
		s.assertShellRoundTrip(t, envmgr)
	})
	t.Run("run passes the values to the command only", func(t *testing.T) {
		marker := filepath.Join(t.TempDir(), "helper-started")
		r := s.envmgrRun(t, envmgr, marker, unlocked())
		if r.exitCode != 0 || strings.TrimSpace(r.stdout) != "done" {
			t.Fatalf("run: exit %d, stdout %q, stderr %q", r.exitCode, r.stdout, r.stderr)
		}
	})
	t.Run("locked use fails fast, prints nothing and does not prompt", func(t *testing.T) {
		s.resetPinentryMarker(t)
		for _, shellName := range []string{"bash", "powershell"} {
			r := s.envmgr(t, envmgr, nil, "use", "dev", "--shell", shellName)
			assertFailedQuietly(t, r, "API_KEY", "work/api/dev", "without prompting", "envmgr use dev --shell "+shellName)
			assertFast(t, r.elapsed)
			if strings.Contains(r.stderr, "identity did not match") || strings.Contains(r.stderr, "envmgr follow") {
				t.Fatalf("stderr %q quotes gopass or names another command", r.stderr)
			}
		}
		if s.pinentryStarted() {
			t.Fatal("envmgr use without a terminal started the pinentry")
		}
	})
	t.Run("locked run does not start the command", func(t *testing.T) {
		marker := filepath.Join(t.TempDir(), "helper-started")
		r := s.envmgrRun(t, envmgr, marker, nil)
		assertFailedQuietly(t, r, "API_KEY", "work/api/dev", "without prompting", "envmgr run dev -- <command>")
		if _, err := os.Stat(marker); err == nil {
			t.Fatal("the command was started although a secret could not be read")
		}
	})
	t.Run("use of a missing path prints nothing", func(t *testing.T) {
		r := s.envmgr(t, envmgr, unlocked(), "use", "missing", "--shell", "bash")
		assertFailedQuietly(t, r, "API_KEY", "work/nope", "gopass ls")
	})
	t.Run("cmd refuses a profile with references", func(t *testing.T) {
		r := s.envmgr(t, envmgr, unlocked(), "use", "dev", "--shell", "cmd")
		assertFailedQuietly(t, r, "envmgr run dev")
	})
}

func assertFailedQuietly(t *testing.T, r envmgrResult, wantInStderr ...string) {
	t.Helper()
	if r.exitCode == 0 || r.stdout != "" {
		t.Fatalf("exit %d, stdout %q; want a failure with empty stdout", r.exitCode, r.stdout)
	}
	for _, want := range wantInStderr {
		if !strings.Contains(r.stderr, want) {
			t.Fatalf("stderr %q does not mention %q", r.stderr, want)
		}
	}
}

// envmgr runs the built binary in the sandbox with no terminal (so it never
// prompts) and records its stderr for the leak check.
func (s *sandbox) envmgr(t *testing.T, envmgr string, extraEnv []string, args ...string) envmgrResult {
	t.Helper()
	return s.runChild(t, envmgr, args, s.envWith(extraEnv...))
}

func (s *sandbox) envmgrRun(t *testing.T, envmgr, marker string, extraEnv []string) envmgrResult {
	t.Helper()
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := append(s.envWith(extraEnv...), wantedEnv()...)
	env = append(env, helperVar+"=1", helperMarkerVar+"="+marker)
	return s.runChild(t, envmgr, []string{"run", "dev", "--", helper}, env)
}

func (s *sandbox) runChild(t *testing.T, exe string, args, env []string) envmgrResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env, cmd.Dir = env, s.root
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	detach(cmd)
	start := time.Now()
	err := cmd.Run()
	result := envmgrResult{stdout: stdout.String(), stderr: stderr.String(), elapsed: time.Since(start)}
	s.texts = append(s.texts, result.stderr)
	if ctx.Err() != nil {
		t.Fatalf("%s %s did not finish within %s", filepath.Base(exe), strings.Join(args, " "), setupTimeout)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		result.exitCode = exitErr.ExitCode()
		return result
	}
	if err != nil {
		t.Fatalf("%s: %v", exe, err)
	}
	return result
}

// wantedEnv gives the helper and the shell scripts the expected values, so
// they can compare without printing any value.
func wantedEnv() []string {
	names := []string{"URL"}
	env := []string{"WANT_URL=" + literalURL}
	for _, ps := range profileSecrets {
		names = append(names, ps.name)
		env = append(env, "WANT_"+ps.name+"="+ps.value)
	}
	return append(env, checkNamesVar+"="+strings.Join(names, " "))
}

// assertShellRoundTrip evaluates `envmgr use` and then `envmgr deactivate` in
// a real shell (PowerShell on Windows, bash elsewhere). The script prints only
// variable names, never values.
func (s *sandbox) assertShellRoundTrip(t *testing.T, envmgr string) {
	t.Helper()
	shellExe, args := s.shellCommand(t)
	env := append(s.envWith(unlocked()...), wantedEnv()...)
	env = append(env, "ENVMGR_BIN="+envmgr)
	r := s.runChild(t, shellExe, args, env)
	if r.exitCode != 0 || strings.TrimSpace(r.stdout) != "done" {
		t.Fatalf("shell round trip: exit %d, stdout %q, stderr %q", r.exitCode, r.stdout, r.stderr)
	}
	if !strings.Contains(r.stderr, `activated profile "dev"`) {
		t.Fatalf("envmgr use did not report the activation: %q", r.stderr)
	}
}

func (s *sandbox) shellCommand(t *testing.T) (string, []string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		script := s.path("roundtrip.ps1")
		mustWrite(t, script, powershellRoundTrip)
		exe := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		return exe, []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script}
	}
	script := s.path("roundtrip.sh")
	mustWrite(t, script, bashRoundTrip)
	exe, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("bash is needed for the shell round trip: %v", err)
	}
	return exe, []string{"--noprofile", "--norc", script}
}

const bashRoundTrip = `export API_KEY=previous-key
code=$("$ENVMGR_BIN" use dev --shell bash) || { echo use-failed; exit 3; }
eval "$code"
for n in $CHECK_NAMES; do w="WANT_$n"; [ "${!n}" = "${!w}" ] || echo "mismatch-$n"; done
[ "$ENVMGR_PROFILE" = dev ] || echo not-active
code=$("$ENVMGR_BIN" deactivate --shell bash) || { echo deactivate-failed; exit 4; }
eval "$code"
[ "$API_KEY" = previous-key ] || echo not-restored-API_KEY
for n in $CHECK_NAMES ENVMGR_PROFILE; do
  [ "$n" = API_KEY ] && continue
  declare -p "$n" >/dev/null 2>&1 && echo "left-$n"
done
echo done
`

const powershellRoundTrip = `$env:API_KEY = 'previous-key'
$code = & $env:ENVMGR_BIN use dev --shell powershell | Out-String
if ($LASTEXITCODE -ne 0) { 'use-failed'; exit 3 }
Invoke-Expression $code
$names = $env:CHECK_NAMES -split ' '
foreach ($n in $names) {
  if ([Environment]::GetEnvironmentVariable($n) -cne [Environment]::GetEnvironmentVariable("WANT_$n")) { "mismatch-$n" }
}
if ($env:ENVMGR_PROFILE -cne 'dev') { 'not-active' }
$code = & $env:ENVMGR_BIN deactivate --shell powershell | Out-String
if ($LASTEXITCODE -ne 0) { 'deactivate-failed'; exit 4 }
Invoke-Expression $code
if ($env:API_KEY -cne 'previous-key') { 'not-restored-API_KEY' }
foreach ($n in $names + 'ENVMGR_PROFILE') {
  if ($n -ne 'API_KEY' -and $null -ne [Environment]::GetEnvironmentVariable($n)) { "left-$n" }
}
'done'
`
