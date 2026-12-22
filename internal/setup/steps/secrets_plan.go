package steps

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/andradev-io/environment-manager/internal/execpath"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// gopassUnconfigured reports whether gopass is on PATH and has no
// configuration file yet. Asking such a gopass anything, even its version,
// makes it create its configuration and store folders, which --plan must not
// do. A location this does not know only makes --plan report "not checked".
func gopassUnconfigured(env *setup.Env) bool {
	environ := env.Secrets.Environ
	if environ == nil {
		environ = os.Environ()
	}
	environ = shell.CleanEnviron(environ)
	if _, found := execpath.Find(environ, "gopass"); !found {
		return false // not installed: the check starts nothing
	}
	var dirs []string
	add := func(name string, sub ...string) {
		if v, ok := execpath.LookupEnv(environ, name); ok && v != "" {
			dirs = append(dirs, filepath.Join(append([]string{v}, sub...)...))
		}
	}
	// GOPASS_HOMEDIR replaces the home folder, so nothing else is looked at.
	if v, ok := execpath.LookupEnv(environ, "GOPASS_HOMEDIR"); ok && v != "" {
		add("GOPASS_HOMEDIR", ".config", "gopass")
	} else {
		add("XDG_CONFIG_HOME", "gopass")
		add("APPDATA", "gopass")
		add("HOME", ".config", "gopass")
		add("USERPROFILE", ".config", "gopass")
		add("HOME", "Library", "Application Support", "gopass")
	}
	for _, d := range dirs {
		for _, name := range []string{"config", "config.yml"} {
			if info, err := os.Stat(filepath.Join(d, name)); err == nil && info.Mode()&fs.ModeType == 0 {
				return false
			}
		}
	}
	return true
}

// unconfiguredStatus is the --plan status of a gopass that was not asked.
func (s *Secrets) unconfiguredStatus(env *setup.Env) (setup.Status, error) {
	refs, problems, err := secretcheck.References(env.Store)
	if err != nil {
		return setup.Status{State: setup.StateUnknown, Summary: err.Error()}, nil
	}
	const detail = "not set up yet; --plan does not run it, which would create its folders"
	st := setup.Status{State: setup.StateNotApplicable, Summary: "no profile has secret references (gopass is " + detail + ")"}
	if len(refs) > 0 {
		st.State, st.Summary = setup.StateUnknown, "gopass: unknown: "+detail
	}
	st.Findings = append(st.Findings, setup.Finding{State: setup.StateUnknown, Item: "gopass", Detail: detail, Fix: "run envmgr secrets status"})
	s.problemFindings(env, &st, problems)
	return st, nil
}
