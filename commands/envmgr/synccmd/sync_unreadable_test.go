package synccmd_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

// corruptProd replaces the selected profile's file with content.
func corruptProd(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(os.Getenv("ENVMGR_HOME"), "profiles", "prod.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A selected profile that cannot be read is reported like every other failed
// activation: not applied, what the shell keeps, and what to do. The error
// text never carries the file's control characters raw.
func TestSyncUnreadableSelectedProfileSaysNotApplied(t *testing.T) {
	cases := map[string]string{
		"syntax":     "{\"vars\": {\x1b]0;owned\x07\x01",
		"validation": `{"vars": {"A\u001b[2K‮": "x"}}`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			budgetSelection(t)
			corruptProd(t, content)
			script := fakeGopass.Use(t)
			out, errOut, err := execute("sync", "--shell", "bash")
			if err == nil || out != "" {
				t.Fatalf("err=%v stdout=%q", err, out)
			}
			msg := err.Error()
			t.Logf("%q", msg)
			for _, part := range []string{`envmgr: profile "prod" NOT applied (`, `); this shell still has "dev". Fix it, then run: eval "$(envmgr follow --shell bash)"`} {
				if !strings.Contains(msg, part) {
					t.Fatalf("%q missing in %q", part, msg)
				}
			}
			if strings.Contains(msg, `NOT applied (profile "prod":`) || strings.Count(msg, "envmgr follow") != 1 {
				t.Fatalf("message %q", msg)
			}
			for _, r := range msg + errOut {
				if r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
					t.Fatalf("control or format character %U in %q", r, msg+errOut)
				}
			}
			if len(script.Calls()) != 0 {
				t.Fatal("gopass ran")
			}
		})
	}
}

// Nothing to do (a pinned shell, or one that already has the selection):
// the error stays as it was.
func TestSyncUnreadableSelectedProfileNothingToDoIsUnchanged(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T){
		"pinned":       func(t *testing.T) { t.Setenv("ENVMGR_PINNED", "1") },
		"already prod": func(t *testing.T) { t.Setenv("ENVMGR_PROFILE", "prod") },
	} {
		t.Run(name, func(t *testing.T) {
			budgetSelection(t)
			corruptProd(t, "{")
			setup(t)
			fakeGopass.Use(t)
			out, _, err := execute("sync", "--shell", "bash")
			if err == nil || out != "" || strings.Contains(err.Error(), "NOT applied") || !strings.HasPrefix(err.Error(), `profile "prod": `) {
				t.Fatalf("err=%v stdout=%q", err, out)
			}
		})
	}
}
