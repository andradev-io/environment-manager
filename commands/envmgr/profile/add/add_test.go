package add

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "envmgr"}
	parent := &cobra.Command{Use: "profile"}
	root.AddCommand(parent)
	CreateCommand(&context.EnvContext{}, parent)
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"profile", "add"}, args...))
	err := root.Execute()
	return errb.String(), err
}

// `profile add` over a source the parent set gives no hint toward adopting
// or replacing it (G3-20) and says the parent set it; over the person's own
// source it keeps the --force hint.
func TestAddOverParentSetSource(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	t.Setenv("ENVMGR_CONFIG_URL", "")
	t.Setenv("ENVMGR_CONFIG_API_KEY", "")
	st := &profile.Store{Dir: dir}
	p := profile.Profile{Name: "dev", Vars: map[string]string{"A": "1"}}
	p.AttachSource(profile.Source{Type: profile.SourceConfigServer, Server: "https://cfg.example.com", App: "billing", Env: "dev"}, true)
	p.RemoteWritten = true
	if err := st.Save(p); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "profiles", "dev.json")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	_, err = run(t, "dev", "--from-config", "billing/dev", "--server", "https://config.example.com")
	if err == nil {
		t.Fatal("no refusal")
	}
	msg := err.Error()
	if strings.Contains(msg, "--force") ||
		!strings.Contains(msg, "its source was set by your parent") || !strings.Contains(msg, "`envmgr config accept dev`") {
		t.Fatalf("text %q", msg)
	}
	if after, _ := os.ReadFile(file); !bytes.Equal(after, before) {
		t.Fatal("profile changed")
	}

	// The person's own source keeps the hint.
	if err := st.Save(profile.Profile{Name: "mine", Vars: map[string]string{}, Source: &profile.Source{Type: profile.SourceConfigServer, Server: "https://cfg.example.com", App: "billing", Env: "dev"}}); err != nil {
		t.Fatal(err)
	}
	_, err = run(t, "mine", "--from-config", "billing/prod", "--server", "https://config.example.com")
	if err == nil || !strings.HasSuffix(err.Error(), "; pass --force to change its source") {
		t.Fatalf("own source: %v", err)
	}
}
