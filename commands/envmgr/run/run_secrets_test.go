package run

import (
	"os"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
	"github.com/andradev-io/environment-manager/internal/secrets"
)

var fakeGopass resolvetest.FakeGopass

func TestMain(m *testing.M) {
	// Tests never prompt (a terminal stdin would let gopass wait for input).
	stdinMode = func(*os.File) secrets.Mode { return secrets.NeverPrompt }
	if os.Getenv("ENVMGR_TEST_HELPER") == "1" {
		// Started as the child of a run test: no fake gopass needed (and no go
		// tool on its PATH).
		os.Exit(m.Run())
	}
	os.Exit(resolvetest.Main(m, &fakeGopass))
}

const runSecret = "run-s3cr3t"

func setupRunSecret(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	t.Setenv("ENVMGR_TEST_HELPER", "1")
	t.Setenv("KEEP", "inherited")
	t.Setenv("RUN_EXIT", "0")
	for _, n := range []string{"RUN_VAR", "ENVMGR_PROFILE", "ENVMGR_VARS"} {
		t.Setenv(n, "")
		os.Unsetenv(n)
	}
	ref := profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/run"}
	if err := (&profile.Store{Dir: dir}).SetSecret("dev", "RUN_VAR", ref); err != nil {
		t.Fatal(err)
	}
	exit = func(int) {}
	t.Cleanup(func() { exit = os.Exit })
}

func TestRunGivesTheSecretToTheCommandOnly(t *testing.T) {
	setupRunSecret(t)
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/run"), resolvetest.Password("work/run", runSecret))
	out, errOut, err := execute("run", "dev", "--", os.Args[0], "-test.run=^TestHelperProcess$")
	if err != nil {
		t.Fatalf("%v (%s)", err, errOut)
	}
	if !strings.Contains(out, "RUN_VAR="+runSecret+"|KEEP=inherited") {
		t.Fatalf("child output %q", out)
	}
	if strings.Contains(errOut, runSecret) {
		t.Fatalf("secret on stderr: %q", errOut)
	}
	if _, ok := os.LookupEnv("RUN_VAR"); ok {
		t.Fatal("secret reached envmgr's own environment")
	}
}

func TestRunDoesNotStartTheCommandWhenASecretFails(t *testing.T) {
	setupRunSecret(t)
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/run"), resolvetest.Locked("work/run"))
	out, errOut, err := execute("run", "dev", "--", os.Args[0], "-test.run=^TestHelperProcess$")
	if err == nil || out != "" {
		t.Fatalf("err=%v out=%q", err, out)
	}
	if !strings.Contains(err.Error(), "RUN_VAR (gopass work/run)") || strings.Contains(err.Error()+errOut, runSecret) {
		t.Fatalf("err=%v stderr=%q", err, errOut)
	}
	if hint := "run `envmgr run dev -- <command>` in a terminal so gopass can ask"; !strings.Contains(err.Error(), hint) || strings.Contains(err.Error(), "envmgr use") {
		t.Fatalf("err %q should say %q and name no other command", err, hint)
	}
}
