package setup

import (
	"fmt"
	"strings"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	isetup "github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/setup/steps"
)

// flagValues are the flags of `envmgr setup` as cobra parsed them (plan
// .claude/plans/phase-3-setup-wizard.md section 2). The phase 5 flags
// (--groups, --from, --accept-agreements, --accept-repo-keys) do not exist
// yet, and no flag creates profiles or stores keys.
type flagValues struct {
	plan, yes, link, copy, allowElevated bool
	steps, skips                         []string
	dotfiles, dotfilesDir, hook, home    string
}

// Flag names.
const (
	flagPlan          = "plan"
	flagStep          = "step"
	flagSkip          = "skip"
	flagYes           = "yes"
	flagDotfiles      = "dotfiles"
	flagDotfilesDir   = "dotfiles-dir"
	flagLink          = "link"
	flagCopy          = "copy"
	flagHook          = "hook"
	flagHome          = "home"
	flagAllowElevated = "allow-elevated"
)

// request is what a run needs from the flags, checked.
type request struct {
	only, skip    []isetup.ID
	explicit      map[isetup.ID]bool // --step ids (setup.Env.Explicit)
	answers       map[string]string  // only the flags given (setup.Env.Inputs.Answers)
	plan, yes     bool
	allowElevated bool
	home          string
}

// hookShells are the shells --hook accepts, in this order.
var hookShells = []string{"powershell", "bash", "zsh", "fish"}

// refusef is a flag error: the command refuses with exit code 2 and main
// prints the message.
func refusef(format string, a ...any) error {
	return exitcode.New(exitcode.Refused, fmt.Errorf(format, a...))
}

// parseFlags checks the flags and builds the request. changed reports
// whether the user gave a flag (so only given flags become answers). Every
// error is an *exitcode.Error with code 2 (exitcode.Refused).
func parseFlags(v flagValues, changed func(string) bool) (request, error) {
	r := request{plan: v.plan, yes: v.yes, allowElevated: v.allowElevated, answers: map[string]string{}}

	if len(v.steps) > 0 && len(v.skips) > 0 {
		return request{}, refusef("--step and --skip cannot be used together")
	}
	ids := func(flag string, values []string) ([]isetup.ID, error) {
		var out []isetup.ID
		for _, s := range values {
			id, err := isetup.ParseID(s)
			if err != nil {
				return nil, refusef("--%s: %v", flag, err)
			}
			out = append(out, id)
		}
		return out, nil
	}
	var err error
	if r.only, err = ids(flagStep, v.steps); err != nil {
		return request{}, err
	}
	if r.skip, err = ids(flagSkip, v.skips); err != nil {
		return request{}, err
	}
	if len(r.only) > 0 {
		r.explicit = map[isetup.ID]bool{}
		for _, id := range r.only {
			r.explicit[id] = true
		}
	}

	// A value flag given with an empty value is a mistake, not "use the
	// default": refuse rather than guess.
	for _, f := range []struct {
		name, value string
	}{{flagDotfiles, v.dotfiles}, {flagDotfilesDir, v.dotfilesDir}, {flagHook, v.hook}, {flagHome, v.home}} {
		if changed(f.name) && strings.TrimSpace(f.value) == "" {
			return request{}, refusef("--%s needs a value", f.name)
		}
	}
	if changed(flagDotfiles) {
		r.answers[steps.AnswerDotfilesSource] = v.dotfiles
	}
	if changed(flagDotfilesDir) {
		r.answers[steps.AnswerDotfilesDir] = v.dotfilesDir
	}

	link, copy := changed(flagLink) && v.link, changed(flagCopy) && v.copy
	switch {
	case link && copy:
		return request{}, refusef("--link and --copy cannot be used together (--copy copies instead of symlinking)")
	case link:
		r.answers[steps.AnswerLinkMode] = steps.LinkModeSymlink
	case copy:
		r.answers[steps.AnswerLinkMode] = steps.LinkModeCopy
	}

	if changed(flagHook) {
		shells, err := parseHookShells(v.hook)
		if err != nil {
			return request{}, err
		}
		r.answers[steps.AnswerHookShells] = shells
	}

	if changed(flagHome) {
		r.home = v.home
	}
	return r, nil
}

// parseHookShells checks a --hook list and returns it normalized (lower
// case, each shell once, in the order of hookShells).
func parseHookShells(list string) (string, error) {
	seen := map[string]bool{}
	for _, f := range strings.Split(list, ",") {
		name := strings.ToLower(strings.TrimSpace(f))
		switch {
		case name == "":
			continue
		case name == "cmd":
			return "", refusef("--hook: cmd has no prompt hook (shells: %s)", strings.Join(hookShells, ", "))
		case !knownHookShell(name):
			return "", refusef("--hook: unknown shell %q (shells: %s)", f, strings.Join(hookShells, ", "))
		}
		seen[name] = true
	}
	var out []string
	for _, s := range hookShells {
		if seen[s] {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return "", refusef("--hook: no shell named (shells: %s)", strings.Join(hookShells, ", "))
	}
	return strings.Join(out, ","), nil
}

func knownHookShell(name string) bool {
	for _, s := range hookShells {
		if s == name {
			return true
		}
	}
	return false
}
