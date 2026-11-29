package setup

import (
	"reflect"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/exitcode"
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
