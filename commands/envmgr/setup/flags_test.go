package setup

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	isetup "github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/setup/steps"
)

// changedSet builds the Changed func of a cobra flag set from a list of flags.
func changedSet(names ...string) func(string) bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return func(n string) bool { return m[n] }
}

// The flag table of plan section 2: which flags become which answers, and
// that a flag the user did not pass leaves no answer behind.
func TestParseFlagsAnswers(t *testing.T) {
	cases := []struct {
		name    string
		v       flagValues
		changed []string
		want    map[string]string
	}{
		{"nothing", flagValues{}, nil, map[string]string{}},
		{"dotfiles", flagValues{dotfiles: "git@example.invalid:me/dot.git"}, []string{flagDotfiles},
			map[string]string{steps.AnswerDotfilesSource: "git@example.invalid:me/dot.git"}},
		{"dotfiles-dir", flagValues{dotfilesDir: "/x/dot"}, []string{flagDotfilesDir},
			map[string]string{steps.AnswerDotfilesDir: "/x/dot"}},
		{"link", flagValues{link: true}, []string{flagLink}, map[string]string{steps.AnswerLinkMode: steps.LinkModeSymlink}},
		{"copy", flagValues{copy: true}, []string{flagCopy}, map[string]string{steps.AnswerLinkMode: steps.LinkModeCopy}},
		{"link=false", flagValues{link: false}, []string{flagLink}, map[string]string{}},
		{"hook normalized", flagValues{hook: " Bash, powershell ,bash,"}, []string{flagHook},
			map[string]string{steps.AnswerHookShells: "powershell,bash"}},
		{"hook all", flagValues{hook: "fish,zsh,bash,powershell"}, []string{flagHook},
			map[string]string{steps.AnswerHookShells: "powershell,bash,zsh,fish"}},
		// A value the user did not pass (cobra default) is no answer.
		{"unchanged value", flagValues{dotfiles: "x", hook: "bash"}, nil, map[string]string{}},
		{"plan yes home elevated", flagValues{plan: true, yes: true, home: "/h", allowElevated: true}, []string{flagPlan, flagYes, flagHome, flagAllowElevated}, map[string]string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, err := parseFlags(c.v, changedSet(c.changed...))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(r.answers, c.want) {
				t.Errorf("answers %v, want %v", r.answers, c.want)
			}
		})
	}
	r, err := parseFlags(flagValues{plan: true, yes: true, home: "/h", allowElevated: true}, changedSet(flagPlan, flagYes, flagHome, flagAllowElevated))
	if err != nil {
		t.Fatal(err)
	}
	if !r.plan || !r.yes || r.home != "/h" || !r.allowElevated {
		t.Errorf("request %+v", r)
	}
}

func TestParseFlagsSteps(t *testing.T) {
	r, err := parseFlags(flagValues{steps: []string{"Hook", "link", "hook"}}, changedSet(flagStep))
	if err != nil {
		t.Fatal(err)
	}
	if want := []isetup.ID{isetup.IDHook, isetup.IDLink, isetup.IDHook}; !reflect.DeepEqual(r.only, want) {
		t.Errorf("only %v", r.only)
	}
	if !reflect.DeepEqual(r.explicit, map[isetup.ID]bool{isetup.IDHook: true, isetup.IDLink: true}) {
		t.Errorf("explicit %v", r.explicit)
	}
	r, err = parseFlags(flagValues{skips: []string{"secrets"}}, changedSet(flagSkip))
	if err != nil {
		t.Fatal(err)
	}
	if r.explicit != nil || !reflect.DeepEqual(r.skip, []isetup.ID{isetup.IDSecrets}) {
		t.Errorf("skip %v explicit %v", r.skip, r.explicit)
	}
}

// Every refused combination is exit code 2 with a message naming the flag.
func TestParseFlagsRefusals(t *testing.T) {
	cases := []struct {
		name    string
		v       flagValues
		changed []string
		msg     string
	}{
		{"step and skip", flagValues{steps: []string{"hook"}, skips: []string{"link"}}, []string{flagStep, flagSkip}, "--step and --skip"},
		{"unknown step", flagValues{steps: []string{"bogus"}}, []string{flagStep}, `unknown step "bogus"`},
		{"empty step", flagValues{steps: []string{""}}, []string{flagStep}, "unknown step"},
		{"unknown skip", flagValues{skips: []string{"nope"}}, []string{flagSkip}, "--skip"},
		{"link and copy", flagValues{link: true, copy: true}, []string{flagLink, flagCopy}, "--link and --copy"},
		{"hook cmd", flagValues{hook: "bash,cmd"}, []string{flagHook}, "cmd has no prompt hook"},
		{"hook unknown", flagValues{hook: "bash,tcsh"}, []string{flagHook}, `unknown shell "tcsh"`},
		{"hook pwsh alias", flagValues{hook: "pwsh"}, []string{flagHook}, "unknown shell"},
		{"hook only commas", flagValues{hook: ", ,"}, []string{flagHook}, "no shell named"},
		{"hook empty", flagValues{hook: ""}, []string{flagHook}, "--hook needs a value"},
		{"dotfiles empty", flagValues{dotfiles: " "}, []string{flagDotfiles}, "--dotfiles needs a value"},
		{"dotfiles-dir empty", flagValues{}, []string{flagDotfilesDir}, "--dotfiles-dir needs a value"},
		{"home empty", flagValues{}, []string{flagHome}, "--home needs a value"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := parseFlags(c.v, changedSet(c.changed...))
			if code := exitcode.Code(err); code != exitcode.Refused {
				t.Fatalf("code %d (%v), want 2", code, err)
			}
			if !strings.Contains(err.Error(), c.msg) {
				t.Errorf("message %q does not contain %q", err, c.msg)
			}
		})
	}
}

// The Packages step's flags fill only the typed request and the two opt-ins,
// never an answer; --from is made absolute and trusted as the person's own
// path (origin path, Private).
func TestParsePackageFlags(t *testing.T) {
	r, err := parseFlags(flagValues{groups: []string{"base", " dev", "base", ""}, from: "p.yaml", acceptAgreements: true, acceptRepoKeys: true},
		changedSet(flagGroups, flagFrom, flagAgreements, flagRepoKeys))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.answers) != 0 {
		t.Errorf("answers %v", r.answers)
	}
	p := r.packages
	if p == nil || !reflect.DeepEqual(p.Groups, []string{"base", "dev"}) || !filepath.IsAbs(p.File) || filepath.Base(p.File) != "p.yaml" {
		t.Fatalf("request %+v", p)
	}
	if p.Policy != pkgfile.Private || p.Origin.Kind != pkgfile.OriginPath || p.Origin.Ref != p.File {
		t.Errorf("trust %+v", p)
	}
	if !r.acceptAgreements || !r.acceptRepoKeys {
		t.Errorf("opt-ins %+v", r)
	}
	r, err = parseFlags(flagValues{acceptAgreements: true}, changedSet())
	if err != nil || r.packages != nil || r.acceptAgreements {
		t.Errorf("unchanged flags: %+v %v", r, err)
	}
	for _, c := range []struct {
		v       flagValues
		changed []string
		msg     string
	}{
		{flagValues{groups: []string{"Base"}}, []string{flagGroups}, "not a group name"},
		{flagValues{groups: []string{" "}}, []string{flagGroups}, "at least one group"},
		{flagValues{from: " "}, []string{flagFrom}, "--from needs a value"},
		{flagValues{from: "hub:ana/x"}, []string{flagFrom}, "on this machine"},
		{flagValues{from: "https://example.invalid/x.yaml"}, []string{flagFrom}, "on this machine"},
	} {
		_, err := parseFlags(c.v, changedSet(c.changed...))
		if exitcode.Code(err) != exitcode.Refused || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%+v: %v", c.v, err)
		}
	}
}

// A package flag that no selected step uses is refused (exit 2): phase 3, "a
// flag that does nothing misleads".
func TestParsePackageFlagsUnusedAreRefused(t *testing.T) {
	refused := []struct {
		v       flagValues
		changed []string
		msg     string
	}{
		{flagValues{yes: true, skips: []string{"packages"}, groups: []string{"base"}}, []string{flagYes, flagSkip, flagGroups}, "--groups does nothing here"},
		{flagValues{skips: []string{"packages"}, groups: []string{"base"}}, []string{flagSkip, flagGroups}, "--groups does nothing here"},
		{flagValues{steps: []string{"hook"}, groups: []string{"base"}}, []string{flagStep, flagGroups}, "--groups does nothing here"},
		{flagValues{skips: []string{"packages"}, from: "p.yaml"}, []string{flagSkip, flagFrom}, "--from does nothing here"},
		{flagValues{yes: true, skips: []string{"packages"}, acceptAgreements: true}, []string{flagYes, flagSkip, flagAgreements}, "--accept-agreements does nothing here"},
		{flagValues{plan: true, skips: []string{"packages"}, acceptRepoKeys: true}, []string{flagPlan, flagSkip, flagRepoKeys}, "--accept-repo-keys does nothing here"},
		{flagValues{steps: []string{"hook"}, acceptAgreements: true}, []string{flagStep, flagAgreements}, "--accept-agreements does nothing here"},
		{flagValues{skips: []string{"packages", "secrets"}, acceptRepoKeys: true}, []string{flagSkip, flagRepoKeys}, "--accept-repo-keys does nothing here"},
	}
	for _, c := range refused {
		_, err := parseFlags(c.v, changedSet(c.changed...))
		if exitcode.Code(err) != exitcode.Refused || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%+v: %v", c.v, err)
		}
	}
	allowed := []struct {
		v       flagValues
		changed []string
	}{
		{flagValues{yes: true, groups: []string{"base"}}, []string{flagYes, flagGroups}},
		{flagValues{steps: []string{"packages"}, groups: []string{"base"}, acceptAgreements: true}, []string{flagStep, flagGroups, flagAgreements}},
		{flagValues{skips: []string{"hook"}, from: "p.yaml"}, []string{flagSkip, flagFrom}},
		// Attended, packages skipped: the secrets step's gopass install reads them.
		{flagValues{skips: []string{"packages"}, acceptAgreements: true, acceptRepoKeys: true}, []string{flagSkip, flagAgreements, flagRepoKeys}},
		{flagValues{steps: []string{"secrets"}, acceptAgreements: true}, []string{flagStep, flagAgreements}},
		// Given as false: asks for nothing, so nothing to mislead.
		{flagValues{yes: true, skips: []string{"packages"}}, []string{flagYes, flagSkip, flagAgreements}},
	}
	for _, c := range allowed {
		if _, err := parseFlags(c.v, changedSet(c.changed...)); err != nil {
			t.Errorf("%+v: %v", c.v, err)
		}
	}
}
