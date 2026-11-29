package packages

import (
	"path/filepath"
	"testing"
)

// A relative ENVMGR_HOME (or HomeDir) would make the lock, approvals and
// package file depend on the current folder: it is an error.
func TestRelativeEnvmgrHomeIsAnError(t *testing.T) {
	for _, c := range []struct {
		goos string
		env  []string
		ok   bool
	}{
		{"linux", []string{"ENVMGR_HOME=rel/home"}, false},
		{"linux", []string{"ENVMGR_HOME=./x"}, false},
		{"linux", []string{"ENVMGR_HOME=/abs"}, true},
		{"windows", []string{`ENVMGR_HOME=rel\home`}, false},
		{"windows", []string{`ENVMGR_HOME=\rooted\no\drive`}, false},
		{"windows", []string{`ENVMGR_HOME=C:\abs`}, true},
		{"darwin", []string{"ENVMGR_HOME=rel"}, false},
	} {
		_, err := envmgrHome(c.goos, c.env)
		if (err == nil) != c.ok {
			t.Errorf("%s %q: %v", c.goos, c.env, err)
		}
	}
	s := &Service{HomeDir: filepath.Join("rel", "home")}
	if _, err := s.Home(); err == nil {
		t.Error("a relative HomeDir was accepted")
	}
	s.HomeDir = t.TempDir()
	if h, err := s.Home(); err != nil || h != s.HomeDir {
		t.Errorf("%q %v", h, err)
	}
}
