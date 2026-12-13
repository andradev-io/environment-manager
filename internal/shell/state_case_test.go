package shell

import (
	"reflect"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// foldEnv simulates the Windows process environment: names compare
// case-insensitively and an existing variable keeps its spelling when it is
// set under another one.
type foldEnv map[string]string

func (e foldEnv) find(name string) (string, bool) {
	for k := range e {
		if strings.EqualFold(k, name) {
			return k, true
		}
	}
	return "", false
}

func (e foldEnv) lookup(name string) (string, bool) {
	k, ok := e.find(name)
	if !ok {
		return "", false
	}
	return e[k], true
}

func (e foldEnv) apply(ops []Op) foldEnv {
	next := foldEnv{}
	for k, v := range e {
		next[k] = v
	}
	for _, o := range ops {
		k, ok := next.find(o.Name)
		if !ok {
			k = o.Name
		}
		if o.Unset {
			delete(next, k)
			continue
		}
		next[k] = o.Value
	}
	return next
}

func useFold(t *testing.T, env foldEnv, p profile.Profile) foldEnv {
	t.Helper()
	ops, err := useOps(env.lookup, p, true, true)
	if err != nil {
		t.Fatal(err)
	}
	return env.apply(ops)
}

func holdsValue(env map[string]string, value string) []string {
	var out []string
	for k, v := range env {
		if v == value {
			out = append(out, k)
		}
	}
	return out
}

// Windows: profile A's API_KEY and profile B's Api_Key are one variable.
// Switching A to B must back up the value from before A, never A's secret,
// so deactivating B cannot bring the secret back.
func TestSwitchCaseVariantDoesNotPersistSecretOnWindows(t *testing.T) {
	a := profile.Profile{Name: "a", Vars: map[string]string{"API_KEY": "a-secret"}}
	b := profile.Profile{Name: "b", Vars: map[string]string{"Api_Key": "b-value"}}
	for _, initial := range []foldEnv{{}, {"api_key": "original"}} {
		e1 := useFold(t, initial, a)
		e2 := useFold(t, e1, b)
		if v, _ := e2.lookup("API_KEY"); v != "b-value" {
			t.Fatalf("after use b: API_KEY=%q in %v", v, e2)
		}
		if names := holdsValue(e2, "a-secret"); len(names) > 0 {
			t.Fatalf("a's secret kept in %v after switching to b: %v", names, e2)
		}
		e3 := e2.apply(DeactivateOps(e2.lookup))
		if !reflect.DeepEqual(e3, initial) {
			t.Fatalf("after deactivate: got %v want %v", e3, initial)
		}
	}
}

// The variable keeps the spelling the shell already uses for it (the one the
// active profile set), so a case-sensitive shell on Windows (Git Bash) still
// has a single variable.
func TestSwitchCaseVariantKeepsManagedSpellingOnWindows(t *testing.T) {
	a := profile.Profile{Name: "a", Vars: map[string]string{"API_KEY": "a-secret"}}
	b := profile.Profile{Name: "b", Vars: map[string]string{"Api_Key": "b-value"}}
	e1 := useFold(t, foldEnv{}, a)
	ops, err := useOps(e1.lookup, b, true, true)
	if err != nil {
		t.Fatal(err)
	}
	want := []Op{
		unsetOp("API_KEY"), unsetOp(PrevPrefix + "API_KEY"),
		unsetOp(PrevPrefix + "API_KEY"), setOp("API_KEY", "b-value"),
		setOp(EnvProfile, "b"), setOp(EnvRev, b.Revision()), setOp(EnvVars, "API_KEY"), setOp(EnvPinned, "1"),
	}
	if !reflect.DeepEqual(ops, want) {
		t.Fatalf("ops\n got %v\nwant %v", ops, want)
	}
}

// Unix: names differing by case are distinct variables.
func TestSwitchCaseVariantStaysDistinctOnUnix(t *testing.T) {
	a := profile.Profile{Name: "a", Vars: map[string]string{"API_KEY": "a-secret"}}
	b := profile.Profile{Name: "b", Vars: map[string]string{"Api_Key": "b-value"}}
	initial := map[string]string{"API_KEY": "original"}
	exactUse := func(env map[string]string, p profile.Profile) map[string]string {
		ops, err := useOps(MapLookup(env), p, true, false)
		if err != nil {
			t.Fatal(err)
		}
		next := copyEnv(env)
		Apply(next, ops)
		return next
	}
	e2 := exactUse(exactUse(initial, a), b)
	want := map[string]string{
		"API_KEY": "original", "Api_Key": "b-value",
		EnvProfile: "b", EnvRev: b.Revision(), EnvVars: "Api_Key", EnvPinned: "1",
	}
	if !reflect.DeepEqual(e2, want) {
		t.Fatalf("after use b:\n got %v\nwant %v", e2, want)
	}
	if got := deactivate(e2); !reflect.DeepEqual(got, initial) {
		t.Fatalf("after deactivate: got %v want %v", got, initial)
	}
	both := profile.Profile{Name: "both", Vars: map[string]string{"API_KEY": "1", "Api_Key": "2"}}
	if e := exactUse(map[string]string{}, both); e["API_KEY"] != "1" || e["Api_Key"] != "2" {
		t.Fatalf("two case variants on unix: %v", e)
	}
}

// Windows: one profile with two names differing only by case would set one
// variable twice; activation is refused instead of picking a value.
func TestProfileWithCaseVariantsRefusedOnWindows(t *testing.T) {
	both := profile.Profile{Name: "both", Vars: map[string]string{"API_KEY": "1", "Api_Key": "2"}}
	_, err := useOps(foldEnv{}.lookup, both, true, true)
	if err == nil || !strings.Contains(err.Error(), `"API_KEY"`) || !strings.Contains(err.Error(), `"Api_Key"`) {
		t.Fatalf("err = %v", err)
	}
}
