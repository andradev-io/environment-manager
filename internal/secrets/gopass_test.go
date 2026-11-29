package secrets

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

func TestReadRunsExactCommandsWithCleanEnvironment(t *testing.T) {
	f := newFake(t,
		versionRule(goodVersion),
		listRule("work/api/dev", "work/db/dev"),
		passwordRule("work/api/dev", "api-secret"),
		fieldRule("work/db/dev", "username", "bob"),
	)
	userEnv := []string{
		"KEEP_ME=yes",
		"GOPASS_DEBUG=1", "GOPASS_DEBUG_LOG=/tmp/x", "GOPASS_DEBUG_LOG_SECRETS=1", "GOPASS_DEBUG_FILES=a",
		"GOPASS_DEBUG_FUNCS=b", "GOPASS_DEBUG_VERBOSE=9", "GOPASS_CPU_PROFILE=c", "GOPASS_MEM_PROFILE=d",
		"GOPASS_CONFIG_COUNT=2", "GOPASS_CONFIG_KEY_0=show.autoclip", "GOPASS_CONFIG_VALUE_0=true",
		"GOPASS_CONFIG_KEY_1=core.follow-references", "GOPASS_CONFIG_VALUE_1=true",
		"GOPASS_NO_NOTIFY=0", "GOPASS_GPG_OPTS=--armor", "PASSWORD_STORE_GPG_OPTS=--ignored",
		"GOPASS_AGE_STDIN_PASSPHRASE=1",
	}
	env := f.env(userEnv...)
	envBefore := slices.Clone(env)
	refs := map[string]profile.SecretRef{
		"DB_USER": fieldRef("work/db/dev", "username"),
		"API_KEY": passwordRef("work/api/dev"),
	}

	values, err := testGopass().Read(context.Background(), refs, Options{Env: env})
	if err != nil {
		t.Fatal(err)
	}

	if want := map[string]string{"API_KEY": "api-secret", "DB_USER": "bob"}; !mapsEqual(values, want) {
		t.Fatalf("values = %q, want %q", values, want)
	}
	if !slices.Equal(env, envBefore) {
		t.Fatal("Read changed Options.Env")
	}
	calls := f.calls()
	wantArgs := [][]string{{"--version"}, {"ls", "--flat"}, passwordArgs("work/api/dev"), fieldArgs("work/db/dev", "username")}
	if got := argsOf(calls); !slices.EqualFunc(got, wantArgs, slices.Equal[[]string]) {
		t.Fatalf("argv = %q, want %q", got, wantArgs)
	}
	wantEnv := append(f.env("KEEP_ME=yes", "PASSWORD_STORE_GPG_OPTS=--ignored"),
		"GOPASS_NO_NOTIFY=1", "GOPASS_NO_REMINDER=1",
		"GOPASS_CONFIG_COUNT=3",
		"GOPASS_CONFIG_KEY_0=core.autosync", "GOPASS_CONFIG_VALUE_0=false",
		"GOPASS_CONFIG_KEY_1=show.autoclip", "GOPASS_CONFIG_VALUE_1=false",
		"GOPASS_CONFIG_KEY_2=show.fuzzysearch", "GOPASS_CONFIG_VALUE_2=false",
		"GOPASS_GPG_OPTS=--armor --pinentry-mode=error",
	)
	for _, c := range calls {
		sentinel, ok := lookupLogged(c.Env, "GOPASS_AGE_PASSWORD")
		if !ok || !strings.HasPrefix(sentinel, "envmgr-never-prompt-") || len(sentinel) < 40 {
			t.Fatalf("GOPASS_AGE_PASSWORD = %q, want a random sentinel", sentinel)
		}
		gotEnv := withoutVars(c.Env, func(n string) bool { return n == "GOPASS_AGE_PASSWORD" })
		if !sameSet(gotEnv, wantEnv) {
			t.Fatalf("env of %q =\n%q\nwant\n%q", c.Args, gotEnv, wantEnv)
		}
		if c.Stdin != "" {
			t.Fatalf("stdin of %q = %q, want the null device", c.Args, c.Stdin)
		}
	}
}

func TestReadUsesAFreshAgeSentinelEachTime(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a"), passwordRule("a", "v"))
	refs := map[string]profile.SecretRef{"A": passwordRef("a")}
	for range 2 {
		if _, err := testGopass().Read(context.Background(), refs, Options{Env: f.env()}); err != nil {
			t.Fatal(err)
		}
	}
	calls := f.calls()
	first, _ := lookupLogged(calls[0].Env, "GOPASS_AGE_PASSWORD")
	second, _ := lookupLogged(calls[len(calls)-1].Env, "GOPASS_AGE_PASSWORD")
	if first == second {
		t.Fatalf("both reads used sentinel %q", first)
	}
}

func TestReadKeepsTheUsersAgePassword(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a"), passwordRule("a", "v"))
	refs := map[string]profile.SecretRef{"A": passwordRef("a")}
	if _, err := testGopass().Read(context.Background(), refs, Options{Env: f.env("GOPASS_AGE_PASSWORD=mine")}); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls() {
		if got, _ := lookupLogged(c.Env, "GOPASS_AGE_PASSWORD"); got != "mine" {
			t.Fatalf("GOPASS_AGE_PASSWORD = %q, want the user's", got)
		}
	}
}

func TestReadKeepsSpacesAndUTF8Verbatim(t *testing.T) {
	password := "  pä ss wörd ✓\t "
	multiLine := "line one\nline two\n"
	f := newFake(t, versionRule(goodVersion), listRule("a/b", "with space/ü"),
		passwordRule("with space/ü", password), fieldRule("a/b", "note", multiLine))
	refs := map[string]profile.SecretRef{"P": passwordRef("with space/ü"), "N": fieldRef("a/b", "note")}

	values, err := testGopass().Read(context.Background(), refs, Options{Env: f.env()})
	if err != nil {
		t.Fatal(err)
	}
	if values["P"] != password || values["N"] != multiLine {
		t.Fatalf("values = %q", values)
	}
}

func TestReadReadsEachPathAndFieldOnce(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a"),
		passwordRule("a", "pw"), fieldRule("a", "user", "bob"))
	refs := map[string]profile.SecretRef{
		"A1": passwordRef("a"), "A2": passwordRef("a"), "A3": fieldRef("a", "user"), "A4": fieldRef("a", "user"),
	}

	values, err := testGopass().Read(context.Background(), refs, Options{Env: f.env()})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"A1": "pw", "A2": "pw", "A3": "bob", "A4": "bob"}; !mapsEqual(values, want) {
		t.Fatalf("values = %q", values)
	}
	wantArgs := [][]string{{"--version"}, {"ls", "--flat"}, passwordArgs("a"), fieldArgs("a", "user")}
	if got := argsOf(f.calls()); !slices.EqualFunc(got, wantArgs, slices.Equal[[]string]) {
		t.Fatalf("argv = %q, want %q", got, wantArgs)
	}
}

func TestReadWithNoReferencesRunsNothing(t *testing.T) {
	f := newFake(t)
	values, err := testGopass().Read(context.Background(), nil, Options{Env: f.env()})
	if err != nil || values == nil || len(values) != 0 {
		t.Fatalf("Read(nil) = %v, %v; want an empty map", values, err)
	}
	if calls := f.calls(); calls != nil {
		t.Fatalf("ran %q", argsOf(calls))
	}
}

func TestReadRejectsInvalidReferencesBeforeRunningAnything(t *testing.T) {
	cases := map[string]profile.SecretRef{
		"unknown provider": {Provider: "vault", Path: "a"},
		"empty path":       {Provider: profile.ProviderGopass},
		"control in path":  {Provider: profile.ProviderGopass, Path: "a\nb"},
		"dash field":       {Provider: profile.ProviderGopass, Path: "a", Field: "-c"},
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, versionRule(goodVersion), listRule("a"), passwordRule("a", "v"))
			refs := map[string]profile.SecretRef{"GOOD": passwordRef("a"), "BAD": bad}
			values, err := testGopass().Read(context.Background(), refs, Options{Env: f.env()})
			var refErr *RefError
			if values != nil || !errors.Is(err, ErrInvalidReference) || !errors.As(err, &refErr) || refErr.Var != "BAD" {
				t.Fatalf("Read = %v, %v; want ErrInvalidReference for BAD", values, err)
			}
			if calls := f.calls(); calls != nil {
				t.Fatalf("ran %q", argsOf(calls))
			}
		})
	}
}

func TestReadRefusesFoldersAndMissingPaths(t *testing.T) {
	for _, path := range []string{"work/api", "work/api/", "WORK/API/DEV", `work\api\dev`, "work/api/dev ", "nope"} {
		t.Run(path, func(t *testing.T) {
			f := newFake(t, versionRule(goodVersion), listRule("work/api/dev"),
				passwordRule(path, "folder listing\n└── dev\n"), passwordRule("work/api/dev", "v"))
			refs := map[string]profile.SecretRef{"A": passwordRef("work/api/dev"), "B": passwordRef(path)}
			values, err := testGopass().Read(context.Background(), refs, Options{Env: f.env()})
			var refErr *RefError
			if values != nil || !errors.Is(err, ErrPathNotFound) || !errors.As(err, &refErr) {
				t.Fatalf("Read = %v, %v; want ErrPathNotFound", values, err)
			}
			if refErr.Var != "B" || refErr.Ref.Path != path || !strings.Contains(err.Error(), "B (gopass "+path+")") {
				t.Fatalf("error = %v (%+v)", err, refErr)
			}
			if got := argsOf(f.calls()); len(got) != 2 {
				t.Fatalf("ran %q; want only --version and ls", got)
			}
		})
	}
}

func TestReadReportsNoStore(t *testing.T) {
	f := newFake(t, versionRule(goodVersion),
		fakeRule{Args: []string{"ls", "--flat"}, Exit: 6, Stderr: "Error: no store found\n"})
	refs := map[string]profile.SecretRef{"A": passwordRef("a")}
	values, err := testGopass().Read(context.Background(), refs, Options{Env: f.env()})
	var batchErr *Error
	if values != nil || !errors.Is(err, ErrNoStore) || !errors.As(err, &batchErr) {
		t.Fatalf("Read = %v, %v; want ErrNoStore", values, err)
	}
	if !strings.Contains(err.Error(), "no store found") || !strings.Contains(err.Error(), "gopass setup") {
		t.Fatalf("error = %v", err)
	}
}

func TestReadReportsAFailedListing(t *testing.T) {
	f := newFake(t, versionRule(goodVersion),
		fakeRule{Args: []string{"ls", "--flat"}, Exit: 1, Stdout: "HELP-TEXT-MARK usage"})
	_, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Env: f.env()})
	if !errors.Is(err, ErrReadFailed) || strings.Contains(err.Error(), "HELP-TEXT-MARK") {
		t.Fatalf("Read error = %v", err)
	}
}

// What gopass 1.17.3 (age backend, sandboxed: see realgopass) and GnuPG print
// for each failure of a never-prompt show.
const (
	ageLockedStderr = "❌ Decryption failed: failed to decrypt /home/x/.config/gopass/age/identities: failed to decrypt: identity did not match any of the recipients: incorrect identity for recipient block: incorrect passphrase\n\nfailed to retrieve secret \"work/api/dev\": failed to decrypt\n"
	gpgLockedStderr = "gpg: decryption failed: No secret key\n"
	noFieldStderr   = "key not found in entry\n"
	noPWStderr      = "no password to display, check the body of the entry instead\n"
	vanishedStderr  = "failed to retrieve secret \"work/api/dev\": entry is not in the password store\n"
)

func TestReadClassifiesFailedShows(t *testing.T) {
	cases := []struct {
		name       string
		ref        profile.SecretRef
		stderr     string
		cause      error
		promptHelp bool
		want       []string
		unwanted   []string
	}{
		{"locked age key", passwordRef("work/api/dev"), ageLockedStderr, ErrDecrypt, true,
			[]string{"could not decrypt it without prompting", "locked or needs a passphrase"}, []string{"identity did not match", "identities"}},
		{"locked gpg key", fieldRef("work/api/dev", "user"), gpgLockedStderr, ErrDecrypt, true,
			[]string{"without prompting", "locked"}, []string{"No secret key"}},
		{"missing field", fieldRef("work/api/dev", "nofield"), noFieldStderr, ErrFieldNotFound, false,
			[]string{`no field "nofield"`, "envmgr secrets ref"}, []string{"locked", "passphrase", "prompting"}},
		{"no password line", passwordRef("work/api/dev"), noPWStderr, ErrNoPassword, false,
			[]string{"has no password", "--field"}, []string{"locked", "passphrase", "prompting"}},
		{"entry vanished after ls", passwordRef("work/api/dev"), vanishedStderr, ErrPathNotFound, false,
			[]string{"gopass ls"}, []string{"locked", "passphrase"}},
		{"unknown failure", passwordRef("work/api/dev"), "something unexpected\n", ErrReadFailed, true,
			[]string{"exit code 11", "locked or need a passphrase", "entry or field may be wrong"}, []string{"something unexpected"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, versionRule(goodVersion), listRule("work/api/dev"),
				fakeRule{Args: showArgs(tc.ref), Exit: 11, Stdout: "STDOUT-MARK", Stderr: tc.stderr})
			values, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"API_KEY": tc.ref}, Options{Env: f.env()})

			var refErr *RefError
			if values != nil || !errors.Is(err, tc.cause) || !errors.As(err, &refErr) || refErr.Var != "API_KEY" {
				t.Fatalf("Read = %v, %v; want %v", values, err, tc.cause)
			}
			if tc.cause != ErrPathNotFound && !errors.Is(err, ErrReadFailed) {
				t.Fatalf("%v is not an ErrReadFailed", err)
			}
			if PromptMayHelp(err) != tc.promptHelp {
				t.Fatalf("PromptMayHelp = %v, want %v", !tc.promptHelp, tc.promptHelp)
			}
			msg := err.Error()
			if !strings.HasPrefix(msg, "API_KEY ("+tc.ref.Describe()+"): ") {
				t.Fatalf("error %q does not start with the reference", msg)
			}
			if rest := len(msg) - len("API_KEY") - len(tc.ref.Path); rest > 250 {
				t.Fatalf("error is %d characters without the variable and path: %q", rest, msg)
			}
			for _, want := range tc.want {
				if !strings.Contains(msg, want) {
					t.Fatalf("error %q lacks %q", msg, want)
				}
			}
			for _, unwanted := range append(tc.unwanted, "STDOUT-MARK", "envmgr use", "envmgr follow", "gopass said") {
				if strings.Contains(msg, unwanted) || strings.Contains(refErr.Detail, unwanted) {
					t.Fatalf("error %q contains %q", msg, unwanted)
				}
			}
		})
	}
}

// A failing show can print part of the decrypted entry on stderr (a parse
// error of a multi-line entry, say): none of it may reach the error, even when
// it was not read before and looks like an ordinary gopass message.
func TestReadNeverQuotesTheStderrOfAFailedShow(t *testing.T) {
	leaky := "Error: failed to parse YAML: line 3: mapping values are not allowed near \"cert: SECRET-LIKE-CONTENT\"\nSECOND-LINE-SECRET\n"
	f := newFake(t, versionRule(goodVersion), listRule("work/yaml"),
		fakeRule{Args: fieldArgs("work/yaml", "cert"), Exit: 1, Stderr: leaky})

	values, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"CERT": fieldRef("work/yaml", "cert")}, Options{Env: f.env()})

	if values != nil || !errors.Is(err, ErrReadFailed) {
		t.Fatalf("Read = %v, %v; want ErrReadFailed", values, err)
	}
	assertNoValue(t, err, "SECRET-LIKE-CONTENT", "SECOND-LINE-SECRET", "failed to parse", "mapping values")
}

func TestReadInteractiveFailureSaysTheMessageIsAbove(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a"),
		fakeRule{Args: fieldArgs("a", "nofield"), Exit: 11, Stderr: noFieldStderr})
	var terminal bytes.Buffer
	opts := Options{Mode: Interactive, Env: f.env(), Stderr: &terminal}

	_, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"A": fieldRef("a", "nofield")}, opts)

	if !errors.Is(err, ErrReadFailed) || PromptMayHelp(err) || !strings.Contains(err.Error(), "message is above") {
		t.Fatalf("Read error = %v (PromptMayHelp %v)", err, PromptMayHelp(err))
	}
	if terminal.String() != noFieldStderr {
		t.Fatalf("terminal got %q, want gopass's own message", terminal.String())
	}
}

func TestReadReportsEveryMissingPathAtOnce(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a"), passwordRule("a", "v"))
	refs := map[string]profile.SecretRef{"C": passwordRef("a"), "B": passwordRef("work/y"), "A": fieldRef("work/x", "f")}

	values, err := testGopass().Read(context.Background(), refs, Options{Env: f.env()})

	var batchErr *Error
	if values != nil || !errors.Is(err, ErrPathNotFound) || !errors.As(err, &batchErr) || len(batchErr.Refs) != 2 {
		t.Fatalf("Read = %v, %v; want one ErrPathNotFound for A and B", values, err)
	}
	if batchErr.Refs[0].Var != "A" || batchErr.Refs[1].Var != "B" {
		t.Fatalf("Refs = %v, %v", batchErr.Refs[0], batchErr.Refs[1])
	}
	for _, want := range []string{"A (gopass work/x field f)", "B (gopass work/y)", "gopass ls"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "C (") {
		t.Fatalf("error %q names a reference that exists", err)
	}
	if got := argsOf(f.calls()); len(got) != 2 {
		t.Fatalf("ran %q; want only --version and ls", got)
	}
}

func TestReadCapsTheStderrLineOfAListing(t *testing.T) {
	f := newFake(t, versionRule(goodVersion),
		fakeRule{Args: []string{"ls", "--flat"}, Exit: 1, Stderr: strings.Repeat("x", 5000)})
	_, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Env: f.env()})
	var batchErr *Error
	if !errors.As(err, &batchErr) || len(batchErr.Detail) > 250 || !strings.Contains(batchErr.Detail, "gopass said: xxx") {
		t.Fatalf("detail: %v", err)
	}
}

func TestReadReportsAListingStderrLineWithoutEscapes(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), fakeRule{
		Args:   []string{"ls", "--flat"},
		Exit:   1,
		Stderr: "\x1b[31mError: broken store\x1b[0m‮\x07\nSECOND-LINE-MARK\n",
	})
	_, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Env: f.env()})
	msg := fmt.Sprint(err)
	if !errors.Is(err, ErrReadFailed) || !strings.Contains(msg, "Error: broken store") {
		t.Fatalf("Read error = %v", err)
	}
	for _, unwanted := range []string{"SECOND-LINE-MARK", "\x1b", "\x07", "‮"} {
		if strings.Contains(msg, unwanted) {
			t.Fatalf("error %q contains %q", msg, unwanted)
		}
	}
}

func TestReadFailsOnHelpTextOnStdout(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a"),
		fakeRule{Args: passwordArgs("a"), Exit: 1, Stdout: "NAME:\n   gopass show - HELP-TEXT-MARK\n"})
	values, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Env: f.env()})
	if values != nil || !errors.Is(err, ErrReadFailed) || strings.Contains(err.Error(), "HELP-TEXT-MARK") {
		t.Fatalf("Read = %v, %v", values, err)
	}
}

func TestReadRejectsUnusableValues(t *testing.T) {
	cases := []struct {
		name  string
		ref   profile.SecretRef
		rule  fakeRule
		value string
	}{
		{"newline in password", passwordRef("a"), passwordRule("a", "VALUE-ONE\nVALUE-TWO"), "VALUE-ONE"},
		{"trailing newline in password", passwordRef("a"), passwordRule("a", "VALUE-ONE\n"), "VALUE-ONE"},
		{"NUL in password", passwordRef("a"), passwordRule("a", "VALUE\x00ONE"), "VALUE"},
		{"NUL in field", fieldRef("a", "k"), fieldRule("a", "k", "VALUE\x00ONE\n"), "VALUE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, versionRule(goodVersion), listRule("a"), tc.rule)
			values, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"A": tc.ref}, Options{Env: f.env()})
			if values != nil || !errors.Is(err, ErrUnusableValue) {
				t.Fatalf("Read = %v, %v; want ErrUnusableValue", values, err)
			}
			assertNoValue(t, err, tc.value)
		})
	}
}

func TestReadIsAllOrNothingAndKeepsValuesOutOfErrors(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a", "b"),
		passwordRule("a", "FIRST-SECRET-VALUE"),
		fakeRule{Args: passwordArgs("b"), Exit: 11, Stdout: "SECOND-SECRET-VALUE", Stderr: "debug: FIRST-SECRET-VALUE decrypted\n"})
	refs := map[string]profile.SecretRef{"A": passwordRef("a"), "B": passwordRef("b")}

	values, err := testGopass().Read(context.Background(), refs, Options{Env: f.env()})

	if values != nil || !errors.Is(err, ErrReadFailed) {
		t.Fatalf("Read = %v, %v; want nil and ErrReadFailed", values, err)
	}
	assertNoValue(t, err, "FIRST-SECRET-VALUE", "SECOND-SECRET-VALUE")
}

func TestReadChecksTheVersion(t *testing.T) {
	cases := map[string]fakeRule{
		"too old":      versionRule("gopass 1.16.9 (abc) go1.22 linux amd64\n"),
		"garbage":      versionRule("hello world\n"),
		"no patch":     versionRule("gopass 1.17\n"),
		"help on exit": {Args: []string{"--version"}, Exit: 1, Stdout: "NAME: HELP-TEXT-MARK\n"},
	}
	for name, rule := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, rule, listRule("a"), passwordRule("a", "v"))
			values, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Env: f.env()})
			var batchErr *Error
			if values != nil || !errors.Is(err, ErrVersion) || !errors.As(err, &batchErr) || strings.Contains(err.Error(), "HELP-TEXT-MARK") {
				t.Fatalf("Read = %v, %v; want ErrVersion", values, err)
			}
			if got := argsOf(f.calls()); len(got) != 1 {
				t.Fatalf("ran %q after a bad version", got)
			}
		})
	}
}

func TestReadAcceptsNewerVersions(t *testing.T) {
	for _, out := range []string{"gopass 1.17.0\n", "gopass v1.18.0-rc1 (x)\n", "gopass 2.0.0+meta\n"} {
		f := newFake(t, versionRule(out), listRule("a"), passwordRule("a", "v"))
		if _, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Env: f.env()}); err != nil {
			t.Fatalf("%q: %v", out, err)
		}
	}
}

func TestReadLooksUpGopassOnlyInTheGivenPath(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a"), passwordRule("a", "v"))
	refs := map[string]profile.SecretRef{"A": passwordRef("a")}
	t.Setenv("PATH", fakeBinDir)
	t.Chdir(fakeBinDir)
	sep := string(os.PathListSeparator)
	paths := map[string][]string{
		"no PATH":        {},
		"empty PATH":     {"PATH="},
		"dot":            {"PATH=."},
		"empty entries":  {"PATH=" + sep + sep},
		"relative entry": {"PATH=" + filepath.Join("..", filepath.Base(fakeBinDir))},
	}
	for name, pathEnv := range paths {
		t.Run(name, func(t *testing.T) {
			env := append([]string{"FAKE_GOPASS_SCRIPT=" + f.script, "SystemRoot=" + os.Getenv("SystemRoot")}, pathEnv...)
			_, err := testGopass().Read(context.Background(), refs, Options{Env: env})
			var batchErr *Error
			if !errors.Is(err, ErrNotInstalled) || !errors.As(err, &batchErr) {
				t.Fatalf("Read error = %v; want ErrNotInstalled", err)
			}
			if calls := f.calls(); calls != nil {
				t.Fatalf("ran gopass from the current directory or process PATH: %q", argsOf(calls))
			}
		})
	}
}

func TestReadInteractiveUsesTheTerminalForShowOnly(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a"),
		fakeRule{Args: passwordArgs("a"), Stdout: "v", Stderr: "Enter passphrase: "})
	stdin := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(stdin, []byte("TERMINAL-STAND-IN"), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(stdin)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	var stderr bytes.Buffer
	opts := Options{
		Mode:   Interactive,
		Env:    f.env("GOPASS_GPG_OPTS=--armor", "GOPASS_AGE_STDIN_PASSPHRASE=1"),
		Stdin:  in,
		Stderr: &stderr,
	}

	values, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"A": passwordRef("a")}, opts)

	if err != nil || values["A"] != "v" {
		t.Fatalf("Read = %v, %v", values, err)
	}
	if stderr.String() != "Enter passphrase: " {
		t.Fatalf("terminal stderr = %q", stderr.String())
	}
	calls := f.calls()
	if calls[0].Stdin != "" || calls[1].Stdin != "" || calls[2].Stdin != "TERMINAL-STAND-IN" {
		t.Fatalf("stdin per call = %q, %q, %q", calls[0].Stdin, calls[1].Stdin, calls[2].Stdin)
	}
	show := calls[2].Env
	if got, _ := lookupLogged(show, "GOPASS_GPG_OPTS"); got != "--armor" {
		t.Fatalf("GOPASS_GPG_OPTS = %q, want the user's unchanged", got)
	}
	if _, set := lookupLogged(show, "GOPASS_AGE_PASSWORD"); set {
		t.Fatal("GOPASS_AGE_PASSWORD set in Interactive mode")
	}
	if _, set := lookupLogged(show, "GPG_TTY"); set {
		t.Fatal("GPG_TTY set although stdin is not a terminal")
	}
	if runtime.GOOS != "windows" && calls[2].PGRP != testProcessGroup() {
		t.Fatalf("interactive gopass in group %d, want the terminal's %d", calls[2].PGRP, testProcessGroup())
	}
}

func TestReadNeverPromptRunsInItsOwnSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process groups are a Unix concept")
	}
	f := newFake(t, versionRule(goodVersion), listRule("a"), passwordRule("a", "v"))
	if _, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Env: f.env()}); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls() {
		if c.PGRP != c.PID {
			t.Fatalf("%q ran in group %d, want its own (%d)", c.Args, c.PGRP, c.PID)
		}
	}
}

func TestMissingListsPathsNotInTheStore(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a", "work/api/dev"))
	missing, err := testGopass().Missing(context.Background(), []string{"b", "a", "work/api", "b", "work/api/dev"}, Options{Env: f.env()})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"b", "work/api"}; !slices.Equal(missing, want) {
		t.Fatalf("Missing = %q, want %q", missing, want)
	}
	wantArgs := [][]string{{"--version"}, {"ls", "--flat"}}
	if got := argsOf(f.calls()); !slices.EqualFunc(got, wantArgs, slices.Equal[[]string]) {
		t.Fatalf("argv = %q, want %q (never a show)", got, wantArgs)
	}
}

func TestMissingWithNoPathsRunsNothing(t *testing.T) {
	f := newFake(t)
	missing, err := testGopass().Missing(context.Background(), nil, Options{Env: f.env()})
	if err != nil || missing != nil || f.calls() != nil {
		t.Fatalf("Missing(nil) = %v, %v", missing, err)
	}
}

func TestMissingReportsNoStore(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), fakeRule{Args: []string{"ls", "--flat"}, Exit: 6})
	if _, err := testGopass().Missing(context.Background(), []string{"a"}, Options{Env: f.env()}); !errors.Is(err, ErrNoStore) {
		t.Fatalf("Missing error = %v; want ErrNoStore", err)
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func sameSet(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}
