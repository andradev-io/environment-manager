package setup

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/prompt"
	isetup "github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/setup/steps"
)

// flagValues are the flags of `envmgr setup` as cobra parsed them (plan
// .claude/plans/phase-3-setup-wizard.md section 2, and the Packages step's
// flags of .claude/plans/phase-5-package-install.md section 4). No flag
// creates profiles or stores keys, and no flag reaches the steps through a
// file: --from names a package file, whose content only ever fills the
// package request.
type flagValues struct {
	plan, yes, link, copy, allowElevated bool
	acceptAgreements, acceptRepoKeys     bool
	steps, skips, groups                 []string
	dotfiles, dotfilesDir, hook, home    string
	from                                 string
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
	flagGroups        = "groups"
	flagFrom          = "from"
	flagAgreements    = "accept-agreements"
	flagRepoKeys      = "accept-repo-keys"
)

// request is what a run needs from the flags, checked.
type request struct {
	only, skip    []isetup.ID
	explicit      map[isetup.ID]bool // --step ids (setup.Env.Explicit)
	answers       map[string]string  // only the flags given (setup.Env.Inputs.Answers)
	plan, yes     bool
	allowElevated bool
	home          string
	// packages is the Packages step's request (--groups, --from); nil when
	// neither was given.
	packages                         *ipkg.Request
	acceptAgreements, acceptRepoKeys bool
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

	if err := parsePackageFlags(&r, v, changed); err != nil {
		return request{}, err
	}
	if err := refuseUnusedFlags(r, changed); err != nil {
		return request{}, err
	}
	return r, nil
}

// selects reports whether the run selects step id (registry.Select's rule:
// in --step when given, and not in --skip).
func (r request) selects(id isetup.ID) bool {
	for _, s := range r.skip {
		if s == id {
			return false
		}
	}
	if len(r.only) == 0 {
		return true
	}
	return r.explicit[id]
}

// refuseUnusedFlags refuses a package flag that no selected step would use
// (phase 3: a flag that does nothing misleads). --groups and --from fill the
// Packages step's request. --accept-agreements and --accept-repo-keys are
// read by the Packages step, and by the Secrets step's gopass install, which
// it offers only in an attended run (never under --yes or --plan).
func refuseUnusedFlags(r request, changed func(string) bool) error {
	packages := r.selects(isetup.IDPackages)
	gopass := r.selects(isetup.IDSecrets) && !r.yes && !r.plan
	why := "the packages step is not selected"
	if r.selects(isetup.IDSecrets) {
		why += " (and the secrets step installs gopass only when you run envmgr setup without --yes and --plan)"
	}
	for _, f := range []struct {
		name  string
		given bool
		used  bool
	}{
		{flagGroups, changed(flagGroups), packages},
		{flagFrom, changed(flagFrom), packages},
		{flagAgreements, r.acceptAgreements, packages || gopass},
		{flagRepoKeys, r.acceptRepoKeys, packages || gopass},
	} {
		if !f.given || f.used {
			continue
		}
		if f.name == flagGroups || f.name == flagFrom {
			return refusef("--%s does nothing here: the packages step is not selected; drop --%s, or select the packages step", f.name, f.name)
		}
		return refusef("--%s does nothing here: %s; drop --%s", f.name, why, f.name)
	}
	return nil
}

// parsePackageFlags checks --groups, --from, --accept-agreements and
// --accept-repo-keys. --from takes a local file only in this version (hub
// and URL forms are phase 7); a path the person typed is trusted as theirs
// (Private, origin path), and the file's own origin key still lowers it.
func parsePackageFlags(r *request, v flagValues, changed func(string) bool) error {
	r.acceptAgreements = changed(flagAgreements) && v.acceptAgreements
	r.acceptRepoKeys = changed(flagRepoKeys) && v.acceptRepoKeys
	var groups []string
	if changed(flagGroups) {
		seen := map[string]bool{}
		for _, g := range v.groups {
			g = strings.TrimSpace(g)
			switch {
			case g == "":
				continue
			case !pkgid.ValidName(g):
				return refusef("--groups: %q is not a group name (1-64 lower-case letters, digits, '.', '_' and '-')", g)
			case seen[g]:
				continue
			}
			seen[g] = true
			groups = append(groups, g)
		}
		if len(groups) == 0 {
			return refusef("--groups needs at least one group name")
		}
	}
	from := ""
	if changed(flagFrom) {
		from = strings.TrimSpace(v.from)
		switch {
		case from == "":
			return refusef("--from needs a value: a package file on this machine")
		case strings.HasPrefix(strings.ToLower(from), "hub:") || strings.Contains(from, "://"):
			return refusef("--from takes a package file on this machine in this version of envmgr, not %q", from)
		}
		abs, err := filepath.Abs(from)
		if err != nil {
			return refusef("--from %q: %v", from, err)
		}
		from = abs
	}
	if len(groups) == 0 && from == "" {
		return nil
	}
	req := &ipkg.Request{Groups: groups}
	if from != "" {
		req.File, req.Policy, req.Origin = from, pkgfile.Private, pkgfile.Origin{Kind: pkgfile.OriginPath, Ref: from}
	}
	r.packages = req
	return nil
}

// checkFromFile is the review rule of --from (phase 5 plan, section 4): the
// file must be there, and someone else's file (it carries an origin key) is
// refused with --yes before any step runs, since nothing of it may be
// installed unattended. A file that does not parse is left to the Packages
// step, which reports it blocked with the line to fix.
func checkFromFile(req request) error {
	if req.packages == nil || req.packages.File == "" {
		return nil
	}
	p := req.packages.File
	loc, err := pkgfile.Locate(p, "", "")
	if err != nil {
		return refusef("--from: %s", printable(err.Error()))
	}
	if !req.yes || req.plan {
		return nil
	}
	data, err := pkgfile.Read(loc)
	if err != nil {
		return refusef("--from: %s", printable(err.Error()))
	}
	f, err := pkgfile.Parse(data, pkgfile.Private)
	if err != nil || f.Effective == pkgfile.Private {
		return nil
	}
	ref := ""
	if f.Origin != nil && f.Origin.Ref != "" {
		ref = " (" + ipkg.Safe(f.Origin.Ref) + ")"
	}
	return refusef("--from %s is a copy of someone else's setup%s: --yes installs nothing of it. Run envmgr setup --from %s in a terminal and confirm it yourself, or make the copy yours first: envmgr packages adopt --file %s",
		printable(p), ref, printable(p), printable(p))
}

func printable(s string) string { return prompt.Printable(s) }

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
