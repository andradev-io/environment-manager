package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// The Secrets tab (phase 2, E3): whether gopass is usable, every secret
// reference of every profile and whether its path is listed, test reads that
// never prompt and throw the value away, and the hand-over to "gopass setup"
// or "gopass clone" when gopass has no store. gopass runs only once the tab
// was opened, always in the background and cancellable. Nothing here holds a
// secret value; names, paths and gopass messages are escaped before drawing.

type secretsMode int

const (
	secretsNormal          secretsMode = iota
	secretsTesting                     // a test read runs (esc cancels)
	secretsDetails                     // the box of the selected row
	secretsSetupChoice                 // new store or clone
	secretsSetupURL                    // asking for the clone URL
	secretsSetupChecking               // checking that there still is no store
	secretsInstallPlanning             // installer.Plan runs (esc cancels); secrets_screen_install.go
	secretsInstallReview               // the plan, scrollable; y runs it, default no
)

// refKey identifies a reference row across checks.
type refKey struct {
	profile, variable string
	ref               profile.SecretRef
}

func keyOf(r secretcheck.Reference) refKey {
	return refKey{profile: r.Profile, variable: r.Var, ref: r.Ref}
}

// secretsTest is a running test read.
type secretsTest struct {
	job  *job
	what string // "API_KEY of \"dev\"" or "all references"
	all  bool
	key  refKey // the reference tested (not all)
}

// secretsCheckMsg is a status and listing check (never decrypts).
type secretsCheckMsg struct {
	gen    uint64
	report secretcheck.Report
	err    error
}

// secretsTestMsg is a test read's result. It holds no value: Verify and
// Check throw values away.
type secretsTestMsg struct {
	gen    uint64
	all    bool
	report secretcheck.Report // all
	err    error              // all: Check's error; one: Verify's when nothing was read
	tested bool               // one: the reference was read (result is its outcome)
	result error              // one: nil = readable
}

type secretsTickMsg struct{ gen uint64 }

// setupStatusMsg is the check right before gopass setup or clone runs.
type setupStatusMsg struct {
	gen    uint64
	status secretcheck.StoreStatus
}

// setupDoneMsg: the handed-over gopass ended.
type setupDoneMsg struct {
	name string
	err  error
}

type secretsScreen struct {
	env *env

	shown    bool // opened at least once: gopass may run from then on
	checked  bool // a check finished
	report   secretcheck.Report
	checkErr error // the profiles could not be listed
	cursor   int

	mode     secretsMode
	check    *job // a running status and listing check (keys stay free)
	test     *secretsTest
	setupJob *job

	clone    bool   // the setup clones
	cloneURL string // only between the URL prompt and the start of gopass
	urlInput textinput.Model

	detail notice

	inst secretsInstall // the gopass install action (secrets_screen_install.go)

	status    string
	statusErr bool
}

func newSecretsScreen(e *env) *secretsScreen {
	s := &secretsScreen{env: e}
	s.urlInput = e.styles.newInput("clone URL: ", 0)
	s.urlInput.EchoMode = textinput.EchoPassword // may carry credentials
	return s
}

func (s *secretsScreen) Title() string { return "Secrets" }

func (s *secretsScreen) Capturing() bool { return s.mode != secretsNormal }

// ClaimsKey implements KeyClaimer: while a check runs, esc cancels it
// instead of quitting.
func (s *secretsScreen) ClaimsKey(key string) bool {
	return s.mode == secretsNormal && s.check != nil && key == "esc"
}

func (s *secretsScreen) setStatus(msg string, isErr bool) { s.status, s.statusErr = msg, isErr }

func (s *secretsScreen) Status() (string, bool) {
	if s.status != "" {
		return s.status, s.statusErr
	}
	switch {
	case s.test != nil:
		return fmt.Sprintf("testing %s without prompting: %ds (gives up after %s); esc cancels",
			s.test.what, int(time.Since(s.test.job.started).Seconds()), secretsBudget), false
	case s.mode == secretsSetupChecking:
		return "checking gopass before it runs; esc cancels", false
	case s.mode == secretsInstallPlanning && s.inst.job != nil:
		return fmt.Sprintf("planning the gopass install (asks the package managers, changes nothing): %ds; esc cancels",
			int(time.Since(s.inst.job.started).Seconds())), false
	case s.check != nil:
		return "checking gopass and the references (never decrypts); esc cancels", false
	}
	return "", false
}

// OnShow implements Shower: the first show starts the first check; later
// shows check again only when the references in the store changed.
func (s *secretsScreen) OnShow() tea.Cmd {
	if !s.shown {
		s.shown = true
		return s.startCheck()
	}
	if s.mode == secretsNormal && s.check == nil && s.referencesChanged() {
		return s.startCheck()
	}
	return nil
}

// referencesChanged compares the store (read without gopass) with the table.
func (s *secretsScreen) referencesChanged() bool {
	refs, problems, err := secretcheck.References(s.env.store)
	if err != nil {
		return true
	}
	if len(refs) != len(s.report.References) || len(problems) != len(s.report.Problems) {
		return true
	}
	for i, r := range refs {
		if keyOf(r) != keyOf(s.report.References[i]) {
			return true
		}
	}
	for i, p := range problems {
		if p.Profile != s.report.Problems[i].Profile {
			return true
		}
	}
	return false
}

// startCheck runs the status and listing check again (test results are
// cleared by its report).
func (s *secretsScreen) startCheck() tea.Cmd {
	s.env.jobs.cancel(s.check)
	store, checker := s.env.store, s.env.checker
	jb, cmd := s.env.jobs.start(func(ctx context.Context, gen uint64) tea.Msg {
		r, err := secretcheck.Check(ctx, checker, store, secretcheck.CheckOptions{})
		return secretsCheckMsg{gen: gen, report: r, err: err}
	})
	s.check = jb
	s.setStatus("", false)
	return cmd
}

func (s *secretsScreen) finishCheck(msg secretsCheckMsg) tea.Cmd {
	if s.check == nil || s.check.gen != msg.gen {
		return nil
	}
	s.check = nil
	switch {
	case errors.Is(msg.err, context.Canceled), errors.Is(msg.err, context.DeadlineExceeded):
		s.setStatus("the check was cancelled", false)
		return nil
	case msg.err != nil:
		s.checked, s.checkErr, s.report = true, msg.err, secretcheck.Report{Status: msg.report.Status}
	default:
		s.checked, s.checkErr, s.report = true, nil, msg.report
	}
	s.cursor = clamp(s.cursor, 0, s.rows()-1)
	return nil
}

func (s *secretsScreen) rows() int { return len(s.report.References) + len(s.report.Problems) }

// selectedRef is the highlighted reference, or nil (a problem row, or none).
func (s *secretsScreen) selectedRef() *secretcheck.Reference {
	if s.cursor >= 0 && s.cursor < len(s.report.References) {
		return &s.report.References[s.cursor]
	}
	return nil
}

func (s *secretsScreen) selectedProblem() *secretcheck.Problem {
	i := s.cursor - len(s.report.References)
	if i >= 0 && i < len(s.report.Problems) {
		return &s.report.Problems[i]
	}
	return nil
}

func (s *secretsScreen) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case secretsCheckMsg:
		return s, s.finishCheck(msg)
	case secretsTestMsg:
		return s, s.finishTest(msg)
	case secretsTickMsg:
		return s, s.tickAgain(msg)
	case setupStatusMsg:
		return s, s.finishSetupStatus(msg)
	case setupDoneMsg:
		return s, s.finishSetup(msg)
	case installPlanMsg:
		return s, s.finishInstallPlan(msg)
	case installDoneMsg:
		return s, s.finishInstall(msg)
	}
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		if s.mode == secretsSetupURL {
			var cmd tea.Cmd
			s.urlInput, cmd = s.urlInput.Update(msg)
			return s, cmd
		}
		return s, nil
	}
	switch s.mode {
	case secretsTesting:
		return s, s.updateTesting(km)
	case secretsDetails:
		return s, s.updateDetails(km)
	case secretsSetupChoice:
		return s, s.updateSetupChoice(km)
	case secretsSetupURL:
		return s, s.updateSetupURL(km)
	case secretsSetupChecking:
		return s, s.updateSetupChecking(km)
	case secretsInstallPlanning:
		return s, s.updateInstallPlanning(km)
	case secretsInstallReview:
		return s, s.updateInstallReview(km)
	}
	return s, s.updateNormal(km)
}

func (s *secretsScreen) updateNormal(km tea.KeyMsg) tea.Cmd {
	s.setStatus("", false)
	switch km.String() {
	case "esc": // claimed only while a check runs
		s.env.jobs.cancel(s.check)
		s.check = nil
		s.env.holdEsc()
		s.setStatus("the check was cancelled", false)
	case "up", "k":
		s.cursor = clamp(s.cursor-1, 0, s.rows()-1)
	case "down", "j":
		s.cursor = clamp(s.cursor+1, 0, s.rows()-1)
	case "home", "g":
		s.cursor = 0
	case "end", "G":
		s.cursor = clamp(s.rows()-1, 0, s.rows()-1)
	case "c":
		return s.startCheck()
	case "t":
		return s.startTestOne()
	case "T":
		return s.startTestAll()
	case "enter":
		s.showDetails()
	case "s":
		return s.startSetup()
	case "i":
		return s.startInstall()
	}
	return nil
}

// readyForTest says why no test can start ("" when one can).
func (s *secretsScreen) readyForTest() string {
	switch {
	case s.check != nil:
		return "wait for the check to finish (esc cancels it)"
	case !s.checked:
		return "gopass was not checked yet; press c"
	case s.checkErr != nil:
		return "the profiles could not be listed; press c to check again"
	case s.report.Status.State != secretcheck.Ready:
		return "nothing can be tested: " + printable(secretcheck.Hint(s.report.Status))
	}
	return ""
}

func (s *secretsScreen) startTestOne() tea.Cmd {
	if why := s.readyForTest(); why != "" {
		s.setStatus(why, true)
		return nil
	}
	r := s.selectedRef()
	switch {
	case r == nil && s.selectedProblem() != nil:
		s.setStatus("this profile cannot be read, so it has nothing to test; enter shows why", true)
		return nil
	case r == nil:
		s.setStatus("no reference selected", true)
		return nil
	case r.Listing == secretcheck.Missing:
		s.setStatus(r.Var+" is not in gopass, so there is nothing to read; enter shows how to fix it", true)
		return nil
	}
	key := keyOf(*r)
	gopass, environ := s.env.gopass(), s.env.cleanEnviron()
	jb, cmd := s.env.jobs.start(func(ctx context.Context, gen uint64) tea.Msg {
		res, err := gopass.Verify(ctx, []secrets.NamedRef{{ID: key.variable, Ref: key.ref}}, secrets.Options{Mode: secrets.NeverPrompt, Env: environ})
		m := secretsTestMsg{gen: gen}
		if len(res) == 1 {
			m.tested, m.result = true, res[0].Err
		} else {
			m.err = err
		}
		return m
	})
	s.test = &secretsTest{job: jb, what: fmt.Sprintf("%s of %q", key.variable, key.profile), key: key}
	s.mode = secretsTesting
	s.setStatus("", false)
	return tea.Batch(cmd, s.tickCmd(jb.gen))
}

func (s *secretsScreen) startTestAll() tea.Cmd {
	if why := s.readyForTest(); why != "" {
		s.setStatus(why, true)
		return nil
	}
	if len(s.report.References) == 0 {
		s.setStatus("there are no references to test", true)
		return nil
	}
	store, checker := s.env.store, s.env.checker
	jb, cmd := s.env.jobs.start(func(ctx context.Context, gen uint64) tea.Msg {
		r, err := secretcheck.Check(ctx, checker, store, secretcheck.CheckOptions{Decrypt: true})
		return secretsTestMsg{gen: gen, all: true, report: r, err: err}
	})
	s.test = &secretsTest{job: jb, what: "all references", all: true}
	s.mode = secretsTesting
	s.setStatus("", false)
	return tea.Batch(cmd, s.tickCmd(jb.gen))
}

func (s *secretsScreen) tickCmd(gen uint64) tea.Cmd {
	if s.env.tick == nil {
		return nil
	}
	return s.env.tick(time.Second, func(time.Time) tea.Msg { return secretsTickMsg{gen: gen} })
}

func (s *secretsScreen) tickAgain(msg secretsTickMsg) tea.Cmd {
	testing := s.test != nil && s.test.job.gen == msg.gen
	planning := s.mode == secretsInstallPlanning && s.inst.job != nil && s.inst.job.gen == msg.gen
	if !testing && !planning {
		return nil
	}
	return s.tickCmd(msg.gen)
}

func (s *secretsScreen) updateTesting(km tea.KeyMsg) tea.Cmd {
	if km.String() != "esc" || s.test == nil {
		return nil
	}
	s.env.jobs.cancel(s.test.job)
	s.env.holdEsc()
	s.test = nil
	s.mode = secretsNormal
	s.setStatus("test cancelled; gopass was stopped", false)
	return nil
}

func (s *secretsScreen) finishTest(msg secretsTestMsg) tea.Cmd {
	t := s.test
	if t == nil || t.job.gen != msg.gen {
		return nil
	}
	s.test = nil
	s.mode = secretsNormal
	if t.all {
		switch {
		case errors.Is(msg.err, context.Canceled), errors.Is(msg.err, context.DeadlineExceeded):
			s.setStatus("test cancelled; gopass was stopped", false)
			return nil
		case msg.err != nil:
			s.setStatus("cannot test: "+printable(msg.err.Error()), true)
			return nil
		}
		s.checked, s.checkErr, s.report = true, nil, msg.report
		s.cursor = clamp(s.cursor, 0, s.rows()-1)
		s.setStatus(s.testSummary(), !s.report.OK())
		return nil
	}
	i := slices.IndexFunc(s.report.References, func(r secretcheck.Reference) bool { return keyOf(r) == t.key })
	if i < 0 {
		return nil // the table was checked again meanwhile
	}
	r := &s.report.References[i]
	if msg.tested {
		applyTestResult(r, msg.result)
	} else {
		r.Decrypt, r.Err = secretcheck.Unreadable, msg.err
	}
	state := testState(*r)
	s.setStatus(fmt.Sprintf("%s: %s", t.what, state), state != "ok")
	return nil
}

// applyTestResult records the outcome of one read, as secretcheck.Check does
// for its reads.
func applyTestResult(r *secretcheck.Reference, err error) {
	switch {
	case err == nil:
		r.Decrypt, r.Err = secretcheck.Readable, nil
	case errors.Is(err, secrets.ErrPathNotFound):
		r.Listing, r.Err = secretcheck.Missing, err // gone since the listing
	default:
		r.Decrypt, r.Err = secretcheck.Unreadable, err
	}
}

func (s *secretsScreen) testSummary() string {
	counts := map[string]int{}
	for _, r := range s.report.References {
		counts[testState(r)]++
	}
	var parts []string
	for _, st := range []string{"ok", "locked", "no field", "failed", "not tested"} {
		if n := counts[st]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, st))
		}
	}
	if n := counts["-"]; n > 0 {
		parts = append(parts, fmt.Sprintf("%d missing", n))
	}
	return "tested all references: " + strings.Join(parts, ", ")
}

// testState is the TEST column: ok, locked, missing (as "-", the LISTED
// column says MISSING), no field, failed, not tested. Always text, never
// colour only.
func testState(r secretcheck.Reference) string {
	switch {
	case r.Listing == secretcheck.Missing, r.Listing == secretcheck.ListUnknown && r.Decrypt == secretcheck.NotTested:
		return "-"
	case r.Decrypt == secretcheck.Readable:
		return "ok"
	case r.Decrypt == secretcheck.Unreadable:
		switch {
		case errors.Is(r.Err, secrets.ErrBatchBudget):
			return "not tested" // the never-prompt budget ran out first
		case errors.Is(r.Err, secrets.ErrDecrypt):
			return "locked"
		case errors.Is(r.Err, secrets.ErrFieldNotFound), errors.Is(r.Err, secrets.ErrNoPassword):
			return "no field"
		default:
			return "failed"
		}
	}
	return "not tested"
}

func listedState(r secretcheck.Reference) string {
	switch r.Listing {
	case secretcheck.Listed:
		return "yes"
	case secretcheck.Missing:
		return "MISSING"
	}
	return "?"
}

// narrowState is the one state column of a narrow terminal.
func narrowState(r secretcheck.Reference) string {
	switch {
	case r.Listing == secretcheck.Missing:
		return "MISSING"
	case r.Listing == secretcheck.ListUnknown && r.Decrypt == secretcheck.NotTested:
		return "?"
	case r.Decrypt == secretcheck.NotTested:
		return "listed"
	}
	return testState(r)
}

// isProblem: the row needs a fix.
func isProblem(r secretcheck.Reference) bool {
	st := testState(r)
	return r.Listing == secretcheck.Missing || st == "locked" || st == "no field" || st == "failed"
}

// showDetails opens the box of the selected row: the full error and the
// next command.
func (s *secretsScreen) showDetails() {
	cmd := s.env.command
	if p := s.selectedProblem(); p != nil {
		show := cmd + " profile show " + p.Profile
		s.detail = notice{
			title: "Profile " + printable(p.Profile),
			lines: []string{
				"cannot read profile: " + printable(p.Err.Error()),
				"",
				"Its references are unknown until the file is fixed. Fix the file, or delete the profile (Profiles tab, D). To see the error in your shell:",
				"  " + printable(show),
			},
			oneLine: show,
		}
		s.mode = secretsDetails
		return
	}
	r := s.selectedRef()
	if r == nil {
		s.setStatus("no reference selected", true)
		return
	}
	listed := map[secretcheck.ListState]string{secretcheck.Listed: "yes", secretcheck.Missing: "no", secretcheck.ListUnknown: "not checked"}[r.Listing]
	lines := []string{
		"secret: " + printable(r.Ref.Describe()),
		"listed in gopass: " + listed,
		"test: " + testState(*r),
	}
	if r.Err != nil {
		lines = append(lines, "", printable(r.Err.Error()))
	}
	check := cmd + " secrets check " + r.Profile + " --decrypt"
	next, one := "", check
	switch {
	case r.Listing == secretcheck.Missing:
		one = cmd + " secrets ref " + r.Profile + " " + r.Var + " <path>"
		next = "Fix the path (gopass ls shows the names): press tab, then s on the variable; or in your shell:"
	case r.Listing == secretcheck.ListUnknown:
		next = printable(secretcheck.Hint(s.report.Status))
		one = cmd + " secrets status"
		next += ". Then check again with c, or in your shell:"
	case r.Decrypt == secretcheck.Unreadable && secrets.PromptMayHelp(r.Err):
		next = "gopass may need a passphrase, which the TUI never asks for. Run this in a terminal (gopass may ask):"
	case r.Decrypt == secretcheck.Unreadable:
		next = "Fix the entry in gopass or the reference (press tab, then s on the variable), then press t again. To check in your shell:"
	case r.Decrypt == secretcheck.Readable:
		next = "gopass reads it without prompting. To check it in your shell:"
	default:
		next = "Press t to test it (never prompts), or run this in a terminal (gopass may ask):"
	}
	lines = append(lines, "", next, "  "+printable(one))
	s.detail = notice{title: fmt.Sprintf("%s in %q", r.Var, r.Profile), lines: lines, oneLine: one}
	s.mode = secretsDetails
}

func (s *secretsScreen) updateDetails(km tea.KeyMsg) tea.Cmd {
	switch km.String() {
	case "c", "y":
		if s.env.copy == nil {
			s.setStatus("copying is not available here; select the command with the mouse", true)
			return nil
		}
		err := s.env.copy(s.detail.oneLine)
		switch {
		case errors.Is(err, ErrCopiedViaTerminal):
			s.mode = secretsNormal
			s.setStatus(err.Error()+": "+printable(s.detail.oneLine), false)
		case err != nil:
			s.setStatus("copy failed: "+printable(err.Error()), true)
		default:
			s.mode = secretsNormal
			s.setStatus("copied: "+printable(s.detail.oneLine), false)
		}
	case "esc", "enter", "q", "n":
		s.mode = secretsNormal
		s.setStatus("", false)
	}
	return nil
}

// startSetup opens the setup dialog; only when gopass has no store.
func (s *secretsScreen) startSetup() tea.Cmd {
	switch {
	case s.check != nil:
		s.setStatus("wait for the check to finish (esc cancels it)", true)
		return nil
	case !s.checked:
		s.setStatus("gopass was not checked yet; press c", true)
		return nil
	case s.report.Status.State == secretcheck.Ready:
		s.setStatus("gopass already has a store; manage it with gopass", true)
		return nil
	case s.report.Status.State != secretcheck.NoStore:
		s.setStatus("a store can be set up once gopass works: "+printable(secretcheck.Hint(s.report.Status)), true)
		return nil
	case s.env.terminal == nil:
		s.setStatus("gopass needs the terminal for its questions; run in your shell: "+s.env.command+" secrets setup", true)
		return nil
	}
	s.clone, s.cloneURL = false, ""
	s.mode = secretsSetupChoice
	return nil
}

func (s *secretsScreen) updateSetupChoice(km tea.KeyMsg) tea.Cmd {
	switch km.String() {
	case "n":
		s.clone = false
		return s.startSetupStatus()
	case "c":
		s.clone = true
		s.urlInput.Reset()
		s.mode = secretsSetupURL
		return s.urlInput.Focus()
	case "esc", "q":
		s.mode = secretsNormal
		s.setStatus("", false)
	}
	return nil
}

func (s *secretsScreen) updateSetupURL(km tea.KeyMsg) tea.Cmd {
	switch km.String() {
	case "esc":
		s.urlInput.Reset()
		s.urlInput.Blur()
		s.mode = secretsNormal
		s.setStatus("nothing was run", false)
		return nil
	case "enter":
		url := s.urlInput.Value()
		if strings.TrimSpace(url) == "" {
			// SetupCommand would build "gopass setup" for "".
			s.setStatus("type the clone URL of the store (esc cancels); nothing was run", true)
			return nil
		}
		// Only checks the URL (and finds gopass); nothing is started.
		if _, err := secrets.SetupCommand(context.Background(), url, secrets.Options{Env: s.env.cleanEnviron()}); errors.Is(err, secrets.ErrCloneURL) {
			s.setStatus(printable(err.Error()), true) // never repeats the URL
			return nil
		}
		s.cloneURL = url
		s.urlInput.Reset()
		s.urlInput.Blur()
		return s.startSetupStatus()
	}
	if !inputSafe(km) {
		// The input would drop those characters silently and gopass would
		// clone another URL; never shown, as the URL may carry credentials.
		s.setStatus(refusedInput+" (the URL is never shown)", true)
		return nil
	}
	s.setStatus("", false)
	var cmd tea.Cmd
	s.urlInput, cmd = s.urlInput.Update(km)
	return cmd
}

// startSetupStatus checks, right before gopass runs, that gopass still has
// no store (as `envmgr secrets setup` does).
func (s *secretsScreen) startSetupStatus() tea.Cmd {
	if s.clone && strings.TrimSpace(s.cloneURL) == "" {
		s.cloneURL, s.mode = "", secretsNormal
		s.setStatus("no clone URL was given; nothing was run", true)
		return nil
	}
	checker := s.env.checker
	jb, cmd := s.env.jobs.start(func(ctx context.Context, gen uint64) tea.Msg {
		return setupStatusMsg{gen: gen, status: secretcheck.Status(ctx, checker)}
	})
	s.setupJob = jb
	s.mode = secretsSetupChecking
	s.setStatus("", false)
	return cmd
}

func (s *secretsScreen) updateSetupChecking(km tea.KeyMsg) tea.Cmd {
	if km.String() != "esc" {
		return nil
	}
	s.env.jobs.cancel(s.setupJob)
	s.env.holdEsc()
	s.setupJob, s.cloneURL = nil, ""
	s.mode = secretsNormal
	s.setStatus("setup cancelled; nothing was run", false)
	return nil
}

// finishSetupStatus hands the terminal to gopass when there still is no
// store. The clone URL is dropped here; it only travels in gopass's
// arguments.
func (s *secretsScreen) finishSetupStatus(msg setupStatusMsg) tea.Cmd {
	if s.mode != secretsSetupChecking || s.setupJob == nil || s.setupJob.gen != msg.gen {
		return nil
	}
	s.setupJob = nil
	s.mode = secretsNormal
	url := s.cloneURL
	s.cloneURL = ""
	s.report.Status = msg.status
	switch msg.status.State {
	case secretcheck.NoStore:
	case secretcheck.Ready:
		s.setStatus("gopass already has a store; manage it with gopass", true)
		return nil
	default:
		s.setStatus("nothing was run: "+printable(secretcheck.Hint(msg.status)), true)
		return nil
	}
	name := "gopass setup"
	if s.clone {
		name = "gopass clone"
		if strings.TrimSpace(url) == "" {
			s.setStatus("no clone URL was given; nothing was run", true)
			return nil
		}
	}
	gopass, err := secrets.SetupCommand(context.Background(), url, secrets.Options{Env: s.env.cleanEnviron()})
	if err != nil {
		s.setStatus("nothing was run: "+printable(err.Error()), true)
		return nil
	}
	tc, err := newTerminalCommand(gopass, s.env.terminal, name,
		"running "+name+"; envmgr does not copy or upload your private key: bring it yourself as described by gopass")
	if err != nil {
		s.setStatus("nothing was run: "+err.Error(), true)
		return nil
	}
	return s.env.exec(tc, func(err error) tea.Msg { return setupDoneMsg{name: name, err: err} })
}

// finishSetup reports how gopass ended and checks again.
func (s *secretsScreen) finishSetup(msg setupDoneMsg) tea.Cmd {
	cmd := s.startCheck()
	if msg.err != nil {
		s.setStatus(endedText(msg.name, msg.err)+"; checking again", true)
	} else {
		s.setStatus(msg.name+" finished; checking again", false)
	}
	return cmd
}

func (s *secretsScreen) ShortHelp() []Hint {
	switch s.mode {
	case secretsTesting, secretsSetupChecking:
		return []Hint{{"esc", "cancel"}, {"ctrl+c", "quit"}}
	case secretsDetails:
		return []Hint{{"c", "copy command"}, {"esc", "close"}}
	case secretsSetupChoice:
		return []Hint{{"n", "new store"}, {"c", "clone"}, {"esc", "cancel"}}
	case secretsSetupURL:
		return []Hint{{"enter", "run gopass clone"}, {"esc", "cancel"}}
	case secretsInstallPlanning:
		return []Hint{{"esc", "cancel"}, {"ctrl+c", "quit"}}
	case secretsInstallReview:
		return s.installReviewHelp()
	}
	var hints []Hint
	if s.check != nil {
		hints = append(hints, Hint{"esc", "cancel check"})
	}
	hints = append(hints, Hint{"c", "check again"}, Hint{"t", "test"}, Hint{"T", "test all"}, Hint{"enter", "details"})
	if s.checked && s.report.Status.State == secretcheck.NoStore {
		hints = append(hints, Hint{"s", "set up store"})
	}
	if s.installShown() {
		hints = append(hints, Hint{"i", "install gopass"})
	}
	return append(hints, Hint{"j/k", "move"})
}

func (s *secretsScreen) FullHelp() []Hint {
	all := []Hint{
		{"up/down, j/k (home/end, g/G)", "move"},
		{"c", "check gopass, the store and every reference's path again (never decrypts; clears test results)"},
		{"t", "test the selected reference: read it without prompting and throw the value away"},
		{"T", "test all references (one batch, gives up after 15s; the rest stay not tested)"},
		{"enter", "details of the selected row: the full error and the next command"},
		{"s", `set up a store when gopass has none: "gopass setup" or "gopass clone <url>"`},
		{"esc", "cancel a running check or test"},
	}
	if s.env.installer != nil {
		all = append(all, Hint{"i", "install gopass when it is missing: shows every command first, runs only after y"})
	}
	return all
}

// View implements Screen.
func (s *secretsScreen) View(w, h int) string {
	st := s.env.styles
	switch s.mode {
	case secretsDetails:
		return renderNotice(st, s.detail, "c copy the command   esc close", w, h)
	case secretsSetupChoice, secretsSetupURL, secretsSetupChecking:
		return s.setupView(w, h)
	case secretsInstallPlanning, secretsInstallReview:
		return s.installView(w, h)
	}
	head := s.headerLines(w)
	if s.rows() == 0 {
		return block(append(head, s.emptyLines(w)...), w, h)
	}
	rowsH := h - len(head) - 1
	if rowsH < 1 {
		// Too short for the table: the selected row first.
		return block(append([]string{s.rowLine(s.cursor, w, true)}, head...), w, h)
	}
	lines := append(head, st.Dim.Render(fit(s.columnsLine(w), w)))
	start, end := window(s.rows(), s.cursor, rowsH)
	for i := start; i < end; i++ {
		lines = append(lines, s.rowLine(i, w, i == s.cursor))
	}
	return block(lines, w, h)
}

func (s *secretsScreen) headerLines(w int) []string {
	st := s.env.styles
	var lines []string
	add := func(style lipgloss.Style, text string) {
		for _, l := range wrapLines(text, w) {
			lines = append(lines, style.Render(l))
		}
	}
	gs := s.report.Status
	switch {
	case !s.checked && s.check != nil:
		lines = append(lines, fit("gopass: checking...", w))
	case !s.checked:
		lines = append(lines, fit("gopass: not checked yet (press c)", w))
	default:
		found := "gopass"
		if gs.Version != "" {
			found += " " + printable(gs.Version)
		}
		switch gs.State {
		case secretcheck.NotInstalled:
			found = "gopass: not installed"
		case secretcheck.Ready, secretcheck.NoStore:
		default:
			found += ": " + gs.State.String()
		}
		if gs.Executable != "" {
			found += "   " + printable(gs.Executable)
		}
		lines = append(lines, fit(found, w))
		switch gs.State {
		case secretcheck.Ready:
			lines = append(lines, fit(fmt.Sprintf("store: ready, %s", plural(gs.Secrets, "secret")), w))
		case secretcheck.NoStore:
			lines = append(lines, fit("store: none", w))
		default:
			lines = append(lines, fit("store: unknown", w))
		}
		if gs.State != secretcheck.Ready {
			hint := printable(secretcheck.Hint(gs))
			if gs.State == secretcheck.NoStore {
				hint += "; or press s to run it from here"
			}
			if gs.State == secretcheck.NotInstalled && s.env.installer != nil {
				hint += "; or press i to install it from here"
			}
			add(st.Error, hint)
		}
	}
	if s.checkErr != nil {
		add(st.Error, "cannot list the profiles: "+printable(s.checkErr.Error()))
	}
	if s.env.kind == shell.Cmd {
		add(st.Dim, "cmd cannot activate profiles with references (their values would be written to a file); use envmgr run or PowerShell")
	}
	problems := len(s.report.Problems)
	for _, r := range s.report.References {
		if isProblem(r) {
			problems++
		}
	}
	title := fmt.Sprintf("References (%d", len(s.report.References))
	if problems > 0 {
		title += ", " + plural(problems, "problem")
	}
	lines = append(lines, st.PaneTitle.Render(fit(title+")", w)))
	return lines
}

func (s *secretsScreen) emptyLines(w int) []string {
	st := s.env.styles
	if !s.checked {
		return nil
	}
	text := "no references; press tab, then s on a variable"
	return []string{st.Dim.Render(fit(text, w))}
}

// column widths of the wide table.
func (s *secretsScreen) widths(w int) (pw, vw, sw int) {
	pw, vw = len("PROFILE"), len("VARIABLE")
	for _, r := range s.report.References {
		pw = max(pw, lipgloss.Width(printable(r.Profile)))
		vw = max(vw, lipgloss.Width(r.Var))
	}
	pw, vw = min(pw, w/5), min(vw, w/4)
	sw = w - 2 - pw - 2 - vw - 2 - 2 - len("MISSING") - 2 - len("not tested")
	return pw, vw, max(sw, 4)
}

func (s *secretsScreen) columnsLine(w int) string {
	if w < MinWidth {
		return "  PROFILE VARIABLE  STATE"
	}
	pw, vw, sw := s.widths(w)
	return "  " + pad("PROFILE", pw) + "  " + pad("VARIABLE", vw) + "  " + pad("SECRET", sw) + "  " + pad("LISTED", len("MISSING")) + "  TEST"
}

func (s *secretsScreen) rowLine(i, w int, sel bool) string {
	st := s.env.styles
	mark := "  "
	if sel {
		mark = "> "
	}
	var text string
	switch {
	case i < len(s.report.References):
		r := s.report.References[i]
		if w < MinWidth {
			text = mark + printable(r.Profile) + " " + r.Var + "  " + narrowState(r)
		} else {
			pw, vw, sw := s.widths(w)
			text = mark + pad(printable(r.Profile), pw) + "  " + pad(r.Var, vw) + "  " + pad(printable(r.Ref.Describe()), sw) +
				"  " + pad(listedState(r), len("MISSING")) + "  " + testState(r)
		}
	case s.selectedProblemAt(i) != nil:
		p := s.selectedProblemAt(i)
		text = mark + printable(p.Profile) + ": cannot read profile (" + printable(p.Err.Error()) + ")"
	}
	text = fit(text, w)
	switch {
	case sel:
		return st.Selected.Render(text)
	case i >= len(s.report.References):
		return st.Error.Render(text)
	}
	return text
}

func (s *secretsScreen) selectedProblemAt(i int) *secretcheck.Problem {
	j := i - len(s.report.References)
	if j >= 0 && j < len(s.report.Problems) {
		return &s.report.Problems[j]
	}
	return nil
}

func (s *secretsScreen) setupView(w, h int) string {
	st := s.env.styles
	n := notice{
		title: "Set up a gopass store",
		lines: []string{
			"envmgr does not copy or upload your private key; bring it yourself as described by gopass.",
			"",
		},
	}
	footer := "esc cancel"
	switch s.mode {
	case secretsSetupChoice:
		n.lines = append(n.lines,
			`n  new store (runs "gopass setup")`,
			`c  clone an existing store (runs "gopass clone <url>")`)
		footer = "n new   c clone   esc cancel"
	case secretsSetupURL:
		s.urlInput.Width = max(w-8-lipgloss.Width(s.urlInput.Prompt), 1)
		n.lines = append(n.lines,
			"The URL is not shown, printed or stored by envmgr; gopass gets it as an argument.",
			s.urlInput.View())
		footer = "enter run gopass clone   esc cancel"
	case secretsSetupChecking:
		n.lines = append(n.lines, st.Dim.Render("checking that gopass still has no store..."))
	}
	return renderNotice(st, n, footer, w, h)
}

// plural is n and noun, with an "s" unless n is 1.
func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
