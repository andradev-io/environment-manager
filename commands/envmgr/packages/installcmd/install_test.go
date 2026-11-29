package installcmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
	"github.com/andradev-io/environment-manager/internal/prompt"
)

// Section 2: refused flag combinations exit 2 before the service is even
// made, and no manager is asked anything.
func TestRefusedFlags(t *testing.T) {
	w := newWorld(t)
	w.withFile(homeFile)
	for _, args := range [][]string{
		{"--yes", "--ask", "jq"},
		{"--plan", "--print", "jq"},
		{"--print", "--json", "jq"},
		{"--expect-plan", strings.Repeat("a", 64), "--plan", "jq"},
		{"--expect-plan", strings.Repeat("a", 64), "--print", "jq"},
		{"--via", "brew"},
		{"--via", "brew", "--group", "base"},
		{"--via", "brew", "--all", "--yes"},
		{"--via", "bogus", "jq"},
		{"--via", "", "jq"},
		{"--all", "jq"},
		{"--all", "--group", "base"},
		{"--file", "", "jq"},
		{"--catalog", " ", "jq"},
		{"--expect-plan", "", "jq"},
		{"--group", ""},
		{"--group", " "},
		{"--bogus"},
		{"--yes=maybe", "jq"},
	} {
		before := w.serviceCalls
		r := w.run(args...)
		if r.code != 2 {
			t.Errorf("%q: code %d %q", args, r.code, r.msg())
		}
		if w.serviceCalls != before {
			t.Errorf("%q: the service was made before the flags were checked", args)
		}
	}
	if q, a := w.r.counts(); q != 0 || a != 0 {
		t.Fatalf("refused runs started %d queries and %d installs", q, a)
	}
}

// An --expect-plan value that is not an id is refused by the engine before
// any query (exit 2).
func TestExpectPlanNotAnID(t *testing.T) {
	w := newWorld(t)
	r := w.run("--expect-plan", "zz", "jq")
	if r.code != 2 || !strings.Contains(r.msg(), "not a plan id") {
		t.Fatalf("code %d %q", r.code, r.msg())
	}
	if q, a := w.r.counts(); q != 0 || a != 0 {
		t.Fatalf("%d queries, %d installs", q, a)
	}
}

// No terminal and none of --yes, --plan, --print: exit 2 at once.
// --expect-plan replaces only envmgr's question (stdin still goes to sudo and
// the managers), so without --yes it needs a terminal too.
func TestNoTerminal(t *testing.T) {
	w := newWorld(t)
	w.terminal = false
	for _, args := range [][]string{{"jq"}, {"--expect-plan", strings.Repeat("a", 64), "jq"}, {"--json", "jq"}} {
		r := w.run(args...)
		if r.code != 2 || !strings.Contains(r.msg(), "needs a terminal") || w.serviceCalls != 0 || r.stdout != "" {
			t.Fatalf("%q: code %d %q, service calls %d, stdout %q", args, r.code, r.msg(), w.serviceCalls, r.stdout)
		}
	}
	for _, args := range [][]string{{"--plan", "jq"}, {"--print", "jq"}, {"--yes", "jq"}} {
		w.r.installed = map[string]bool{}
		if r := w.run(args...); r.code != 0 {
			t.Errorf("%q without a terminal: %d %q", args, r.code, r.msg())
		}
	}
	if len(w.asked) != 0 {
		t.Fatalf("asked %q without a terminal", w.asked)
	}
}

func planID(t *testing.T, stdout string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^Plan id: ([0-9a-f]{64})$`).FindStringSubmatch(stdout)
	if m == nil {
		t.Fatalf("no plan id in\n%s", stdout)
	}
	return m[1]
}

// --expect-plan replaces the question: with the id of --plan (same flags) it
// runs without asking (on a terminal, or with --yes); any other id is exit 2
// with the new plan, and nothing runs.
func TestExpectPlan(t *testing.T) {
	w := newWorld(t)
	r := w.run("--plan", "jq")
	if r.code != 0 {
		t.Fatalf("--plan: %d %q", r.code, r.msg())
	}
	id := planID(t, r.stdout)
	if _, a := w.r.counts(); a != 0 {
		t.Fatal("--plan installed something")
	}

	other := strings.Repeat("0", 64)
	r = w.run("--expect-plan", other, "jq")
	if r.code != 2 || !strings.Contains(r.msg(), "plan changed") || !strings.Contains(r.stderr, "The new plan:") || !strings.Contains(r.stderr, "Plan id: "+id) {
		t.Fatalf("mismatch: %d %q\n%s", r.code, r.msg(), r.stderr)
	}
	if _, a := w.r.counts(); a != 0 || len(w.asked) != 0 {
		t.Fatal("a mismatched --expect-plan ran or asked")
	}

	r = w.run("--expect-plan", id, "jq")
	if r.code != 0 || len(w.asked) != 0 {
		t.Fatalf("matching id: %d %q asked %q\n%s", r.code, r.msg(), w.asked, r.stderr)
	}
	if specs := w.r.attached(); len(specs) != 1 || specs[0].Stdin != w.stdin {
		t.Fatalf("installers %+v: want one, attended (stdin given)", specs)
	}

	// The id depends on the options: --plan --yes gives the id of --yes.
	w.r.installed = map[string]bool{}
	yesID := planID(t, w.run("--plan", "--yes", "jq").stdout)
	if yesID == id {
		t.Fatal("--yes does not change the plan id")
	}
	if r := w.run("--expect-plan", id, "--yes", "jq"); r.code != 2 {
		t.Fatalf("attended id with --yes: %d %q", r.code, r.msg())
	}
	w.terminal = false
	if r := w.run("--expect-plan", yesID, "--yes", "jq"); r.code != 0 {
		t.Fatalf("--yes id with --yes, no terminal: %d %q", r.code, r.msg())
	}
}

func TestExpectPlanJSONShowsTheNewPlan(t *testing.T) {
	w := newWorld(t)
	r := w.run("--expect-plan", strings.Repeat("1", 64), "--json", "jq")
	if r.code != 2 {
		t.Fatalf("code %d %q", r.code, r.msg())
	}
	var doc planJSON
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, r.stdout)
	}
	if doc.Kind != "plan" || doc.ExpectedID != strings.Repeat("1", 64) || doc.ID == "" || doc.ExitCode != 2 || len(doc.Steps) != 1 {
		t.Fatalf("doc %+v", doc)
	}
}

// Enter (the default) is no: nothing runs, exit 0. y runs, and the
// installers get the terminal.
func TestConfirmation(t *testing.T) {
	w := newWorld(t)
	r := w.run("jq", "ripgrep")
	if r.code != 0 || !strings.Contains(r.stdout, "Nothing was run.") || len(w.asked) != 1 {
		t.Fatalf("no: %d %q asked %q\n%s", r.code, r.msg(), w.asked, r.stdout)
	}
	if !strings.Contains(r.stderr, "Without elevation (2):") || !strings.Contains(r.stderr, "/opt/homebrew/bin/brew install --formula jq") {
		t.Fatalf("preview:\n%s", r.stderr)
	}
	if _, a := w.r.counts(); a != 0 {
		t.Fatal("no ran an installer")
	}
	for _, e := range []error{prompt.ErrEndOfInput, prompt.ErrQuit} {
		w.answers = []answer{{err: e}}
		if r := w.run("jq"); r.code != 0 || !strings.Contains(r.stdout, "Nothing was run.") {
			t.Fatalf("%v: %d %q", e, r.code, r.msg())
		}
	}
	if _, a := w.r.counts(); a != 0 {
		t.Fatal("end of input or q ran an installer")
	}

	w.yes(1)
	r = w.run("jq", "ripgrep")
	if r.code != 0 || !strings.Contains(r.stdout, "installed 2") {
		t.Fatalf("yes: %d %q\n%s\n%s", r.code, r.msg(), r.stdout, r.stderr)
	}
	specs := w.r.attached()
	if len(specs) != 2 {
		t.Fatalf("installers %d", len(specs))
	}
	for _, s := range specs {
		if s.Stdin != w.stdin {
			t.Errorf("attended installer without the terminal on stdin")
		}
	}
	if !strings.Contains(r.stdout, installerOut) || !strings.Contains(r.stderr, installerErr) {
		t.Fatalf("installer output not on the terminal:\n%s\n%s", r.stdout, r.stderr)
	}
}

func TestTypedAheadNotDiscarded(t *testing.T) {
	w := newWorld(t)
	w.discardErr = prompt.ErrStaleInput
	r := w.run("jq")
	if r.code != 2 || len(w.asked) != 0 {
		t.Fatalf("code %d %q asked %q", r.code, r.msg(), w.asked)
	}
	if _, a := w.r.counts(); a != 0 {
		t.Fatal("ran after a failed discard")
	}
}

// --yes asks nothing, closes stdin.
func TestYes(t *testing.T) {
	w := newWorld(t)
	r := w.run("--yes", "jq")
	if r.code != 0 || len(w.asked) != 0 {
		t.Fatalf("code %d %q asked %q", r.code, r.msg(), w.asked)
	}
	specs := w.r.attached()
	if len(specs) != 1 || specs[0].Stdin != nil {
		t.Fatalf("installers %+v: want one with stdin closed", specs)
	}
	if !strings.Contains(r.stderr, "/opt/homebrew/bin/brew install --formula jq") {
		t.Fatalf("no preview on stderr:\n%s", r.stderr)
	}
}

// --print: only the command lines on stdout; the warning that they have no
// error handling on stderr; nothing runs.
func TestPrintStdoutIsOnlyTheLines(t *testing.T) {
	w := newWorld(t)
	r := w.run("--print", "jq", "ripgrep")
	if r.code != 0 {
		t.Fatalf("code %d %q", r.code, r.msg())
	}
	// Driver variables, when any, come first on the same line.
	for _, l := range strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n") {
		if !strings.Contains(l, "/opt/homebrew/bin/brew install --formula ") {
			t.Errorf("stdout line %q is not a command line", l)
		}
	}
	if n := strings.Count(r.stdout, "\n"); n != 2 {
		t.Fatalf("stdout has %d lines:\n%s", n, r.stdout)
	}
	if !strings.Contains(r.stderr, "no error handling") || len(w.asked) != 0 {
		t.Fatalf("stderr %q asked %q", r.stderr, w.asked)
	}
	if _, a := w.r.counts(); a != 0 {
		t.Fatal("--print ran an installer")
	}
}

// --json: stdout is exactly one JSON document; installers write to stderr.
func TestJSONStdoutIsPure(t *testing.T) {
	w := newWorld(t)
	w.r.installed["brew:ripgrep"] = true
	r := w.run("--yes", "--json", "jq", "ripgrep", "nosuchpkg")
	if r.code != 1 {
		t.Fatalf("code %d %q", r.code, r.msg())
	}
	dec := json.NewDecoder(strings.NewReader(r.stdout))
	var doc reportDocForTest
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, r.stdout)
	}
	if dec.More() {
		t.Fatalf("more than one document:\n%s", r.stdout)
	}
	if strings.Contains(r.stdout, "INSTALLER") || !strings.Contains(r.stderr, installerOut) || !strings.Contains(r.stderr, installerErr) {
		t.Fatalf("installer output on stdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
	}
	if doc.Version != 1 || doc.Kind != "report" || doc.ExitCode != 1 || doc.ID == "" || doc.NewShell == nil || doc.Warnings == nil {
		t.Fatalf("doc %+v", doc)
	}
	got := map[string]string{}
	for _, it := range doc.Items {
		got[it.Name] = it.Outcome
	}
	if got["jq"] != "installed" || got["ripgrep"] != "present" || got["nosuchpkg"] != "failed" {
		t.Fatalf("items %v", got)
	}
	// The raw text, for the stable field names.
	for _, key := range []string{`"outcome": "installed"`, `"interrupted": false`, `"declined": false`} {
		if !strings.Contains(r.stdout, key) {
			t.Errorf("no %s in\n%s", key, r.stdout)
		}
	}
}

// reportDocForTest reads a report document (install.Outcome only marshals).
type reportDocForTest struct {
	Version     int    `json:"version"`
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	Declined    bool   `json:"declined"`
	ExitCode    int    `json:"exitCode"`
	Interrupted bool   `json:"interrupted"`
	Items       []struct {
		Name    string `json:"name"`
		Outcome string `json:"outcome"`
	} `json:"items"`
	NewShell []string `json:"newShell"`
	Warnings []string `json:"warnings"`
}

func TestPlanJSON(t *testing.T) {
	w := newWorld(t)
	r := w.run("--plan", "--json", "jq")
	if r.code != 0 {
		t.Fatalf("code %d %q", r.code, r.msg())
	}
	var doc planJSON
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, r.stdout)
	}
	if doc.Kind != "plan" || len(doc.ID) != 64 || len(doc.Steps) != 1 || doc.Steps[0].Kind != "install" || doc.Steps[0].Name != "jq" ||
		doc.Steps[0].Argv[0] != "/opt/homebrew/bin/brew" || doc.Items == nil || doc.AdminRefused == nil {
		t.Fatalf("doc %+v", doc)
	}
	// The JSON id is the text id.
	if id := planID(t, w.run("--plan", "jq").stdout); id != doc.ID {
		t.Fatalf("json id %s, text id %s", doc.ID, id)
	}
}

func TestDeclinedJSON(t *testing.T) {
	w := newWorld(t)
	r := w.run("--json", "jq")
	var doc reportDocForTest
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &doc) != nil || !doc.Declined || doc.ExitCode != 0 ||
		len(doc.Items) != 1 || doc.Items[0].Outcome != "not run" {
		t.Fatalf("code %d %+v\n%s", r.code, doc, r.stdout)
	}
	if !strings.Contains(r.stderr, "Continue?") {
		t.Fatalf("question not on stderr:\n%s", r.stderr)
	}
}

// Exit codes of a finished run: 1 when one failed (the others still ran),
// 0 when all are present (no question then), 1 for an unknown name.
func TestExitCodes(t *testing.T) {
	w := newWorld(t)
	w.r.installExit["brew:jq"] = 1
	r := w.run("--yes", "jq", "ripgrep")
	if r.code != 1 || !w.r.installed["brew:ripgrep"] || !strings.Contains(r.stdout, "failed") || !strings.Contains(r.stdout, "Retry: envmgr packages install jq") {
		t.Fatalf("one failed: %d\n%s", r.code, r.stdout)
	}
	if r.err == nil || r.err.(interface{ Unwrap() error }).Unwrap() != nil {
		t.Fatalf("a finished run's error must carry no text (the summary was printed): %v", r.err)
	}

	w.r.installExit = map[string]int{}
	w.r.installed = map[string]bool{"brew:jq": true}
	r = w.run("jq")
	if r.code != 0 || len(w.asked) != 0 || !strings.Contains(r.stdout, "present 1") {
		t.Fatalf("all present: %d asked %q\n%s", r.code, w.asked, r.stdout)
	}

	r = w.run("--plan", "nosuchpkg", "ripgrep")
	if r.code != 1 || !strings.Contains(r.stdout, "nosuchpkg") {
		t.Fatalf("--plan with an unknown name: %d\n%s", r.code, r.stdout)
	}
	if r := w.run("--plan", "Not A Name"); r.code != 1 {
		t.Fatalf("invalid name: %d %q", r.code, r.msg())
	}
}

// Selection: nothing selected and nothing remembered lists the groups and
// exits 2, for install and install --plan alike; no manager is asked.
func TestNothingSelected(t *testing.T) {
	w := newWorld(t)
	r := w.run()
	if r.code != 2 || !strings.Contains(r.msg(), "packages install git") || !strings.Contains(r.msg(), "version: 1") {
		t.Fatalf("no file: %d %q", r.code, r.msg())
	}
	w.withFile(homeFile)
	for _, args := range [][]string{{}, {"--plan"}, {"--yes"}, {"--print"}} {
		r := w.run(args...)
		if r.code != 2 || !strings.Contains(r.msg(), "base (2 items)") || !strings.Contains(r.msg(), "work (1 item)") || !strings.Contains(r.msg(), "--all") {
			t.Errorf("%q: %d %q", args, r.code, r.msg())
		}
	}
	if q, a := w.r.counts(); q != 0 || a != 0 {
		t.Fatalf("%d queries, %d installs", q, a)
	}
	if r := w.run("--yes", "--group", "nope"); r.code != 1 || !strings.Contains(r.msg(), `"base", "work"`) {
		t.Fatalf("unknown group: %d %q", r.code, r.msg())
	}
	if r := w.run("--yes", "--all"); r.code != 0 || !w.r.installed["brew:fd"] || !w.r.installed["brew:jq"] {
		t.Fatalf("--all: %d %q", r.code, r.msg())
	}
}

func TestRememberedGroups(t *testing.T) {
	w := newWorld(t)
	w.withFile(homeFile)
	groupsFile := filepath.Join(w.home, install.GroupsFile)

	// "no" remembers nothing; --no-save neither.
	if r := w.run("--group", "work"); r.code != 0 {
		t.Fatalf("no: %d", r.code)
	}
	w.yes(1)
	if r := w.run("--group", "work", "--no-save"); r.code != 0 {
		t.Fatalf("--no-save: %d %q", r.code, r.msg())
	}
	if _, err := os.Stat(groupsFile); err == nil {
		t.Fatal("groups remembered after no or --no-save")
	}

	w.yes(1)
	if r := w.run("--group", "base"); r.code != 0 {
		t.Fatalf("yes: %d %q", r.code, r.msg())
	}
	data, err := os.ReadFile(groupsFile)
	if err != nil || !strings.Contains(string(data), `"base"`) {
		t.Fatalf("remembered %q %v", data, err)
	}
	w.r.installed = map[string]bool{}
	r := w.run("--yes")
	if r.code != 0 || !strings.Contains(r.stderr, "Using the remembered groups: base") || !w.r.installed["brew:ripgrep"] || w.r.installed["brew:fd"] {
		t.Fatalf("remembered: %d %q\n%s", r.code, r.msg(), r.stderr)
	}

	// A remembered group that no longer exists is named and ignored.
	writeFile(t, groupsFile, `{"version":1,"groups":["gone","work"]}`)
	w.r.installed = map[string]bool{}
	r = w.run("--plan")
	if r.code != 0 || !strings.Contains(r.stderr, `"gone" is no longer in`) || !strings.Contains(r.stdout, "fd") || strings.Contains(r.stdout, "ripgrep") {
		t.Fatalf("partly gone: %d %q\n%s\n%s", r.code, r.msg(), r.stdout, r.stderr)
	}
	writeFile(t, groupsFile, `{"version":1,"groups":["gone"]}`)
	r = w.run("--plan")
	if r.code != 2 || !strings.Contains(r.msg(), "none of the remembered groups exists") || !strings.Contains(r.msg(), "base (2 items)") {
		t.Fatalf("all gone: %d %q", r.code, r.msg())
	}
	// An invalid file is a warning, then no groups.
	writeFile(t, groupsFile, `{"version":2,"groups":["base"]}`)
	r = w.run("--plan")
	if r.code != 2 || !strings.Contains(r.stderr, "warning: the remembered groups") {
		t.Fatalf("invalid: %d %q\n%s", r.code, r.msg(), r.stderr)
	}
}

const theirFile = "version: 1\norigin: {ref: \"hub:ana/work\"}\ngroups:\n  base: [jq]\n"

// Someone else's file (section 2 table): --yes and --expect-plan exit 2
// before any manager query; remembered groups are not applied; a person may
// still review and confirm it; --plan and --print are allowed.
func TestSomeoneElsesFile(t *testing.T) {
	w := newWorld(t)
	w.withFile(theirFile)
	writeFile(t, filepath.Join(w.home, install.GroupsFile), `{"version":1,"groups":["base"]}`)
	for _, args := range [][]string{
		{"--yes", "--group", "base"},
		{"--expect-plan", strings.Repeat("a", 64), "--group", "base"},
		{"--yes", "jq"},
	} {
		r := w.run(args...)
		if r.code != 2 || !strings.Contains(r.msg(), "someone else's setup hub:ana/work") {
			t.Errorf("%q: %d %q", args, r.code, r.msg())
		}
	}
	r := w.run()
	if r.code != 2 || !strings.Contains(r.msg(), "remembered groups are not used") || !strings.Contains(r.msg(), "base (1 item)") {
		t.Fatalf("remembered: %d %q", r.code, r.msg())
	}
	if q, a := w.r.counts(); q != 0 || a != 0 {
		t.Fatalf("refused runs: %d queries, %d installs", q, a)
	}
	if r := w.run("--plan", "--group", "base"); r.code != 0 || !strings.Contains(r.stdout, "Review needed") {
		t.Fatalf("--plan: %d\n%s", r.code, r.stdout)
	}
	if r := w.run("--print", "--group", "base"); r.code != 0 || strings.Contains(r.stdout, "Review") {
		t.Fatalf("--print: %d\n%s", r.code, r.stdout)
	}
	w.yes(1)
	r = w.run("--group", "base")
	if r.code != 0 || !strings.Contains(r.stderr, "Review needed") || !w.r.installed["brew:jq"] {
		t.Fatalf("reviewed: %d %q\n%s", r.code, r.msg(), r.stderr)
	}
	data, _ := os.ReadFile(filepath.Join(w.home, install.GroupsFile))
	if string(data) != `{"version":1,"groups":["base"]}` {
		t.Fatalf("groups written for someone else's file: %s", data)
	}
}

func builtinIndex(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "..", "..", "..", "internal", "packages", "catalog", "builtin", "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("built-in index: %v", err)
	}
	return p
}

// --catalog: --yes is refused (exit 2) unless this is the catalog CI build
// with CI=true; --expect-plan is always refused. The command and the engine
// agree on the CI build (install.CatalogCIBuild).
func TestCatalogCIBuildMatchesTheEngine(t *testing.T) {
	idx := builtinIndex(t)
	w := newWorld(t)
	r := w.run("--yes", "--catalog", idx, "jq")
	if r.code != 2 || !strings.Contains(r.msg(), "--catalog") {
		t.Fatalf("without CI=true: %d %q", r.code, r.msg())
	}
	if r := w.run("--expect-plan", strings.Repeat("a", 64), "--catalog", idx, "jq"); r.code != 2 {
		t.Fatalf("--expect-plan --catalog: %d %q", r.code, r.msg())
	}
	if q, _ := w.r.counts(); q != 0 {
		t.Fatalf("refused --catalog runs queried %d times", q)
	}
	w.env = append(w.env, "CI=true")
	r = w.run("--yes", "--catalog", idx, "jq")
	if install.CatalogCIBuild() {
		if r.code != 0 || !strings.Contains(r.stderr, "catalog CI build") || !w.r.installed["brew:jq"] {
			t.Fatalf("CI build with CI=true: %d %q\n%s", r.code, r.msg(), r.stderr)
		}
	} else if r.code != 2 {
		t.Fatalf("release build with CI=true: %d %q", r.code, r.msg())
	}
	// Attended, --catalog needs a person and gets the question.
	w.env = w.env[:len(w.env)-1]
	w.r.installed = map[string]bool{}
	w.yes(1)
	if r := w.run("--catalog", idx, "jq"); r.code != 0 || len(w.asked) != 1 || !strings.Contains(r.stderr, "Review needed") {
		t.Fatalf("attended --catalog: %d %q asked %q", r.code, r.msg(), w.asked)
	}
}

// sudo envmgr packages install: refused with the reason, nothing asked.
func TestSudoEnvmgr(t *testing.T) {
	w := newWorld(t)
	w.machine = ubuntu
	w.machine.Privilege = platform.Privilege{Root: true, SudoUser: "ana"}
	w.managers = []platform.ManagerInfo{aptInfo}
	w.withFile(homeFile)
	for _, args := range [][]string{{"--yes", "jq"}, {"--plan", "jq"}, {}} {
		r := w.run(args...)
		if r.code != 2 || !strings.Contains(r.msg(), "started with sudo") {
			t.Errorf("%q: %d %q", args, r.code, r.msg())
		}
	}
	if q, a := w.r.counts(); q != 0 || a != 0 {
		t.Fatalf("%d queries, %d installs", q, a)
	}
}

// Two installs at once: the second exits 2 at once, naming the lock.
func TestLock(t *testing.T) {
	w := newWorld(t)
	var second result
	w.r.onAttach = func(proc.Spec) {
		if second.stdout == "" && second.err == nil {
			other := w.sibling()
			second = other.run("--yes", "ripgrep")
		}
	}
	r := w.run("--yes", "jq")
	if r.code != 0 {
		t.Fatalf("first: %d %q", r.code, r.msg())
	}
	if second.code != 2 || !strings.Contains(second.msg(), "packages.lock") {
		t.Fatalf("second: %d %q", second.code, second.msg())
	}
	if w.r.installed["brew:ripgrep"] {
		t.Fatal("the second install ran")
	}
}

// An elevated Windows terminal: winget (found through PATH) is not even
// queried without a yes to the extra question or --allow-elevated; --yes
// never asks it; --plan does not ask it either.
func TestElevatedWindows(t *testing.T) {
	w := newWorld(t).windowsElevated()
	r := w.run("jq") // the extra question: Enter (no)
	if r.code != 3 || len(w.asked) != 1 || w.asked[0] != "Run them as administrator?" || !strings.Contains(r.stderr, "This terminal is elevated") {
		t.Fatalf("no: %d %q asked %q\n%s", r.code, r.msg(), w.asked, r.stderr)
	}
	if q, a := w.r.counts(); q != 0 || a != 0 {
		t.Fatalf("no: %d queries, %d installs", q, a)
	}

	w.asked, w.discards = nil, 0
	w.yes(2)
	r = w.run("jq")
	if r.code != 0 || len(w.asked) != 2 || w.asked[1] != "Continue?" || !w.r.installed["winget:jqlang.jq"] {
		t.Fatalf("yes: %d %q asked %q\n%s", r.code, r.msg(), w.asked, r.stderr)
	}
	if !strings.Contains(r.stderr, "runs as administrator") {
		t.Fatalf("the elevated line is not marked:\n%s", r.stderr)
	}

	w.asked, w.discards = nil, 0
	w.r.installed = map[string]bool{}
	before, _ := w.r.counts()
	for _, args := range [][]string{{"--yes", "jq"}, {"--plan", "jq"}} {
		r := w.run(args...)
		if (args[0] == "--yes" && r.code != 3) || (args[0] == "--plan" && r.code != 0) || len(w.asked) != 0 {
			t.Fatalf("%q: %d %q asked %q", args, r.code, r.msg(), w.asked)
		}
		if !strings.Contains(r.stdout+r.stderr, "--allow-elevated") {
			t.Errorf("%q does not name --allow-elevated:\n%s\n%s", args, r.stdout, r.stderr)
		}
	}
	if q, _ := w.r.counts(); q != before {
		t.Fatal("winget was queried in an elevated terminal without consent")
	}

	// --allow-elevated: no extra question; choco runs under the one question.
	w.yes(1)
	r = w.run("--allow-elevated", "jq")
	if r.code != 0 || len(w.asked) != 1 || w.asked[0] != "Continue?" {
		t.Fatalf("--allow-elevated: %d %q asked %q", r.code, r.msg(), w.asked)
	}
	w.asked, w.discards = nil, 0
	w.yes(1)
	r = w.run("--via", "choco", "--accept-agreements", "jq")
	if r.code != 0 || len(w.asked) != 1 || !w.r.installed["choco:jq"] {
		t.Fatalf("choco: %d %q asked %q\n%s", r.code, r.msg(), w.asked, r.stderr)
	}
}

// --yes with choco and no --accept-agreements: listed as needing you, exit 3.
func TestAgreementsUnderYes(t *testing.T) {
	w := newWorld(t).windowsElevated()
	r := w.run("--yes", "--via", "choco", "jq")
	if r.code != 3 || w.r.installed["choco:jq"] {
		t.Fatalf("code %d %q\n%s", r.code, r.msg(), r.stdout)
	}
}

// A confirmed run of a dotfiles repository file records its approval; "no"
// does not.
func TestApprovalRecordedOnlyAfterYes(t *testing.T) {
	w := newWorld(t)
	repo := t.TempDir()
	if err := (dotfiles.Store{Dir: w.home}).SaveConfig(dotfiles.Config{Dir: repo}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, ".envmgr.packages.yaml"), homeFile)
	approvals := filepath.Join(w.home, "packages-approved.json")
	r := w.run("--yes", "--group", "base")
	if r.code != 3 || w.r.installed["brew:jq"] {
		t.Fatalf("unapproved --yes: %d\n%s", r.code, r.stdout)
	}
	if r := w.run("--group", "base"); r.code != 0 {
		t.Fatalf("no: %d", r.code)
	}
	if _, err := os.Stat(approvals); err == nil {
		t.Fatal("approval recorded after no")
	}
	w.yes(1)
	if r := w.run("--group", "base"); r.code != 0 {
		t.Fatalf("yes: %d %q", r.code, r.msg())
	}
	if _, err := os.Stat(approvals); err != nil {
		t.Fatalf("no approval after yes: %v", err)
	}
}

func TestHelpSaysWhatTheFlagsMayDo(t *testing.T) {
	w := newWorld(t)
	r := w.run("--help")
	for _, want := range []string{"sudo -k", "reads, stores or passes it", "UAC", "--accept-agreements", "licence", "--accept-repo-keys", "signing key",
		"--allow-elevated", "as administrator", "no error handling", "Exit codes", "130 interrupted", "Someone else's package file"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("help has no %q", want)
		}
	}
	if strings.Contains(r.stdout, "installs nothing") {
		t.Error("help says it installs nothing")
	}
}

// The package file edited between --plan and the run with --expect-plan:
// exit 2, the new plan is shown, nothing runs.
func TestExpectPlanAfterTheFileChanged(t *testing.T) {
	w := newWorld(t)
	f := writeFile(t, filepath.Join(t.TempDir(), "p.yaml"), "version: 1\ngroups:\n  base: [jq]\n")
	id := planID(t, w.run("--plan", "--file", f, "--group", "base").stdout)
	writeFile(t, f, "version: 1\ngroups:\n  base: [jq, ripgrep]\n")
	r := w.run("--expect-plan", id, "--file", f, "--group", "base")
	if r.code != 2 || !strings.Contains(r.stderr, "The new plan:") || !strings.Contains(r.stderr, "ripgrep") {
		t.Fatalf("code %d %q\n%s", r.code, r.msg(), r.stderr)
	}
	if _, a := w.r.counts(); a != 0 {
		t.Fatal("ran after the file changed")
	}
}

// The person's flags reach the managers' command lines (and only flags do).
func TestFlagsReachTheCommands(t *testing.T) {
	w := newWorld(t)
	if r := w.run("--print", "jq"); !strings.Contains(r.stdout, "HOMEBREW_NO_ASK=1") {
		t.Fatalf("default brew line:\n%s", r.stdout)
	}
	if r := w.run("--print", "--ask", "jq"); strings.Contains(r.stdout, "HOMEBREW_NO_ASK") {
		t.Fatalf("--ask kept brew's yes:\n%s", r.stdout)
	}
	w = newWorld(t).windowsElevated()
	r := w.run("--print", "--allow-elevated", "jq")
	if strings.Contains(r.stdout, "--accept-package-agreements") || !strings.Contains(r.stdout, "# runs as administrator") {
		t.Fatalf("without --accept-agreements:\n%s", r.stdout)
	}
	r = w.run("--print", "--allow-elevated", "--accept-agreements", "jq")
	if !strings.Contains(r.stdout, "--accept-package-agreements") || !strings.HasPrefix(r.stdout, "& '") {
		t.Fatalf("with --accept-agreements (PowerShell line):\n%s", r.stdout)
	}
}

// Remembered groups name groups, not a file: a run with --file (or
// --catalog) neither saves them nor uses them, so another file's "base" is
// never installed by a later bare run.
func TestRememberedGroupsNotTiedToAFile(t *testing.T) {
	w := newWorld(t)
	w.withFile("version: 1\ngroups:\n  base: [fd]\n")
	other := writeFile(t, filepath.Join(t.TempDir(), "other.yaml"), "version: 1\ngroups:\n  base: [jq]\n")
	groupsFile := filepath.Join(w.home, install.GroupsFile)
	if r := w.run("--yes", "--file", other, "--group", "base"); r.code != 0 || !w.r.installed["brew:jq"] {
		t.Fatalf("--file run: %d %q", r.code, r.msg())
	}
	if _, err := os.Stat(groupsFile); err == nil {
		t.Fatal("groups remembered from a --file run")
	}
	if r := w.run("--yes"); r.code != 2 || w.r.installed["brew:fd"] {
		t.Fatalf("bare run after a --file run: %d %q", r.code, r.msg())
	}
	idx := builtinIndex(t)
	w.yes(1)
	if r := w.run("--catalog", idx, "--group", "base"); r.code != 0 || !w.r.installed["brew:fd"] {
		t.Fatalf("--catalog run: %d %q", r.code, r.msg())
	}
	if _, err := os.Stat(groupsFile); err == nil {
		t.Fatal("groups remembered from a --catalog run")
	}
	// Remembered groups exist: --file without a selection does not use them.
	writeFile(t, groupsFile, `{"version":1,"groups":["base"]}`)
	r := w.run("--plan", "--file", other)
	if r.code != 2 || !strings.Contains(r.msg(), "not used with --file or --catalog") || !strings.Contains(r.msg(), "base (1 item)") {
		t.Fatalf("--file with remembered groups: %d %q", r.code, r.msg())
	}
	if r := w.run("--plan"); r.code != 0 || !strings.Contains(r.stderr, "Using the remembered groups: base") {
		t.Fatalf("bare --plan: %d %q", r.code, r.msg())
	}
}

// The retry line keeps --catalog: retrying with the built-in catalog could
// install something else.
func TestRetryKeepsTheCatalog(t *testing.T) {
	w := newWorld(t)
	idx := builtinIndex(t)
	w.r.installExit["brew:jq"] = 1
	w.yes(1)
	r := w.run("--catalog", idx, "jq")
	if r.code != 1 || !strings.Contains(r.stdout, "Retry: envmgr packages install --catalog ") || !strings.Contains(r.stdout, " jq") {
		t.Fatalf("code %d\n%s", r.code, r.stdout)
	}
	if !strings.Contains(r.stdout, idx) && !strings.Contains(r.stdout, "'"+idx+"'") {
		t.Fatalf("the catalog path is not in the retry line:\n%s", r.stdout)
	}
}

// A plan with a choco install step warns that the administrator PowerShell
// choco hosts can load modules from Documents: in --plan, in the --json
// warnings and in the preview before the question.
func TestChocoModuleWarning(t *testing.T) {
	const warn = "choco runs Windows PowerShell as administrator"
	w := newWorld(t).windowsElevated()
	r := w.run("--plan", "--via", "choco", "jq")
	if r.code != 0 || !strings.Contains(r.stdout, "warning: "+warn) || !strings.Contains(r.stdout, `Documents\WindowsPowerShell\Modules`) {
		t.Fatalf("--plan: %d\n%s", r.code, r.stdout)
	}
	r = w.run("--plan", "--json", "--via", "choco", "jq")
	var doc struct {
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || !strings.Contains(strings.Join(doc.Warnings, "\n"), warn) {
		t.Fatalf("--json warnings %q (%v)", doc.Warnings, err)
	}
	r = w.run("--via", "choco", "jq")
	if !strings.Contains(r.stderr, "warning: "+warn) || len(w.asked) != 1 {
		t.Fatalf("preview before the question:\n%s", r.stderr)
	}
	if r := w.run("--plan", "--allow-elevated", "--via", "winget", "jq"); strings.Contains(r.stdout, warn) {
		t.Fatalf("a winget plan warns about choco:\n%s", r.stdout)
	}
}
