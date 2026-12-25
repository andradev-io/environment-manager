package tui

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Admin panel phase F, section 12 test group 12 (TUI): the Requests tab
// lists the open requests of the current binding, hands approve and reject
// to `envmgr packages pending` by argv (recorded here, never executed) and
// writes nothing to the store.

var reqNow = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

// otherBinding is a binding id that is never the test binding's.
const otherBinding = "fedcba9876543210"

func reqID(d byte) string { return strings.Repeat(string(d), 32) }

// pkgRecord is a valid store record in state, received at received.
func pkgRecord(id, bid, state string, received time.Time) pkgrequest.Record {
	r := pkgrequest.Record{
		ID:          id,
		BindingID:   bid,
		Rev:         1,
		State:       state,
		Spec:        pkgrequest.Spec{Groups: []string{"dev", "tools"}},
		RequestedBy: pkgrequest.RequestedByToken("ci-bot"),
		ReceivedAt:  received,
		ExpiresAt:   received.Add(pkgrequest.Expiry),
	}
	switch state {
	case pkgrequest.StateAwaitingApproval, pkgrequest.StateRunning:
		r.Rev, r.PlannedRev, r.PlannedAt = 2, 2, received.Add(time.Second)
		r.Plan = &pkgrequest.Plan{
			PlanID: strings.Repeat("b", 64),
			Items: []pkgrequest.PlanItem{
				{Name: "git", Status: pkgrequest.StatusInstall, Manager: "winget", ID: "Git.Git"},
				{Name: "jq", Status: pkgrequest.StatusPresent},
			},
			Steps: pkgrequest.PlanSteps{Install: 1},
		}
		if state == pkgrequest.StateRunning {
			r.Rev, r.ApprovedAt = 3, received.Add(time.Minute)
		}
	case pkgrequest.StateFinished:
		r.Rev, r.Reason, r.FinishedAt = 2, pkgrequest.ReasonNothingToInstall, received.Add(time.Minute)
	}
	return r
}

// homeVars are the home and config folders a test of the Requests tab
// points at temp folders (section 12), besides ENVMGR_HOME.
var homeVars = []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"}

// startHomes are those folders as this test binary started with them (the
// real ones), before any test changed them.
var startHomes = func() map[string]string {
	m := map[string]string{"ENVMGR_HOME": os.Getenv("ENVMGR_HOME")}
	for _, k := range homeVars {
		m[k] = os.Getenv(k)
	}
	return m
}()

// isolateHomes points ENVMGR_HOME and every home and config folder at new
// temp folders and returns the envmgr home.
func isolateHomes(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	for _, k := range homeVars {
		t.Setenv(k, t.TempDir())
	}
	return home
}

// requireIsolatedHomes fails a test that did not point ENVMGR_HOME and every
// home and config folder at a temp folder: each is set, differs from the one
// this binary started with and lies under the temp folder.
func requireIsolatedHomes(t *testing.T) {
	t.Helper()
	tmp := filepath.Clean(os.TempDir()) + string(filepath.Separator)
	for k, start := range startHomes {
		v := os.Getenv(k)
		if v == "" || v == start || !strings.HasPrefix(filepath.Clean(v)+string(filepath.Separator), tmp) {
			t.Fatalf("%s is not a temp folder of this test", k)
		}
	}
}

// reqEnv isolates the homes and returns a bound agent folder and its
// binding id.
func reqEnv(t *testing.T) (string, string) {
	t.Helper()
	isolateHomes(t)
	dir, err := remote.AgentDir()
	if err != nil {
		t.Fatal(err)
	}
	cred := make([]byte, remote.SecretBytes)
	if _, err := rand.Read(cred); err != nil {
		t.Fatal(err)
	}
	b := &remote.Binding{
		Parent: "main hub", Addr: "127.0.0.1:7443", Fingerprint: strings.Repeat("cd", 32),
		Credential: hex.EncodeToString(cred), Name: "kid", Role: remote.RoleReadWrite, EnrolledAt: time.Now().UTC(),
	}
	if err := remote.SaveBinding(dir, b); err != nil {
		t.Fatal(err)
	}
	return dir, pkgrequest.BindingIDOf(b.Credential)
}

// seedRequests adds recs to the store of dir through Update.
func seedRequests(t *testing.T, dir string, recs ...pkgrequest.Record) {
	t.Helper()
	s := remote.PackagesStore(dir)
	s.Now = func() time.Time { return reqNow }
	if err := s.Update(func(have []pkgrequest.Record, _ time.Time) ([]pkgrequest.Record, error) {
		return append(have, recs...), nil
	}); err != nil {
		t.Fatal(err)
	}
}

// folderState is every file of dir with its time, mode and content hash.
func folderState(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		h := ""
		if !d.IsDir() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(b)
			h = hex.EncodeToString(sum[:])
		}
		out[p] = info.ModTime().String() + " " + info.Mode().String() + " " + h
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// reqHarness is a TUI with a Requests tab on dir, a fake executable, a
// terminal file and tea.Exec captured: hand-offs are recorded, never run.
type reqHarness struct {
	*harness
	exe string
	ran *[]*terminalCommand
}

func newReqHarness(t *testing.T, dir string) *reqHarness {
	t.Helper()
	requireIsolatedHomes(t)
	bin := t.TempDir()
	exe := filepath.Join(bin, "envmgr.exe")
	if err := os.WriteFile(exe, nil, 0o600); err != nil { // never run: only its path is used
		t.Fatal(err)
	}
	h := &harness{t: t, store: &profile.Store{Dir: t.TempDir()}}
	h.app = New(Options{
		Checker:    missingChecker(),
		Store:      h.store,
		Shell:      shell.Bash,
		Lookup:     shell.MapLookup(map[string]string{}),
		AgentDir:   dir,
		Executable: exe,
		Now:        func() time.Time { return reqNow },
	})
	term, err := os.CreateTemp(t.TempDir(), "term")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	h.app.env.terminal = term
	var ran []*terminalCommand
	h.app.env.exec = func(c tea.ExecCommand, fn tea.ExecCallback) tea.Cmd {
		ran = append(ran, c.(*terminalCommand))
		return nil
	}
	h.app.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	return &reqHarness{harness: h, exe: exe, ran: &ran}
}

func (h *reqHarness) requests() *requestsScreen { return h.app.screens[2].(*requestsScreen) }

// openTab switches to the Requests tab (Profiles, Secrets, Requests).
func (h *reqHarness) openTab() {
	h.t.Helper()
	h.keys("tab", "tab")
	if h.app.active != 2 {
		h.t.Fatalf("active tab %d", h.app.active)
	}
}

func shownIDs(s *requestsScreen) []string {
	out := []string{}
	for _, r := range s.recs {
		out = append(out, r.ID)
	}
	return out
}

func TestRequestsTabListsTheWaitingRequestsOfThisBinding(t *testing.T) {
	dir, bid := reqEnv(t)
	seedRequests(t, dir,
		pkgRecord(reqID('1'), bid, pkgrequest.StateAwaitingApproval, reqNow.Add(-2*time.Hour)),
		pkgRecord(reqID('2'), bid, pkgrequest.StatePlanning, reqNow.Add(-time.Hour)),
		// running for longer than a day: a running request never expires
		pkgRecord(reqID('3'), bid, pkgrequest.StateRunning, reqNow.Add(-30*time.Hour)),
		// past its expiresAt; only a writer's sweep stores expired
		pkgRecord(reqID('4'), bid, pkgrequest.StateAwaitingApproval, reqNow.Add(-pkgrequest.Expiry)),
		pkgRecord(reqID('5'), otherBinding, pkgrequest.StateAwaitingApproval, reqNow.Add(-3*time.Hour)),
		pkgRecord(reqID('6'), bid, pkgrequest.StateFinished, reqNow.Add(-4*time.Hour)),
	)
	before := folderState(t, dir)
	h := newReqHarness(t, dir)
	s := h.requests()
	// The badge is there from the first frame.
	if got := s.Title(); got != "Requests (1)" || !strings.Contains(h.view(), "Requests (1)") {
		t.Fatalf("title %q", got)
	}
	h.openTab()
	if got := shownIDs(s); !reflect.DeepEqual(got, []string{reqID('3'), reqID('1'), reqID('2')}) {
		t.Fatalf("shown %v", got)
	}
	v := h.view()
	for _, want := range []string{"Package requests from main hub", "awaiting approval", "planning", "running",
		"groups: dev, tools, by token:ci-bot", reqID('1')[:8]} {
		if !strings.Contains(v, want) {
			t.Fatalf("%q missing:\n%s", want, v)
		}
	}
	for _, not := range []string{reqID('4')[:8], reqID('5')[:8], reqID('6')[:8]} {
		if strings.Contains(v, not) {
			t.Fatalf("%s is shown:\n%s", not, v)
		}
	}
	// Details of the awaiting request: the plan summary and where the full
	// review is.
	h.keys("j", "enter")
	v = h.view()
	for _, want := range []string{"Request " + reqID('1'), "1 install step(s)", "git: install via winget Git.Git", "jq: present",
		"Requested by: token:ci-bot", "envmgr packages pending approve before it asks"} {
		if !strings.Contains(v, want) {
			t.Fatalf("details: %q missing:\n%s", want, v)
		}
	}
	// esc closes the details and does not quit.
	h.keys("esc")
	if h.quit || s.details {
		t.Fatal("esc did not just close the details")
	}
	h.keys("r", "k", "j", "enter", "esc")
	if after := folderState(t, dir); !reflect.DeepEqual(before, after) {
		t.Fatalf("the TUI changed the agent folder:\nbefore %v\nafter  %v", before, after)
	}
}

func TestRequestsTabHandsOffTheExactArgv(t *testing.T) {
	dir, bid := reqEnv(t)
	seedRequests(t, dir,
		pkgRecord(reqID('a'), bid, pkgrequest.StateAwaitingApproval, reqNow.Add(-3*time.Hour)),
		pkgRecord(reqID('b'), bid, pkgrequest.StatePlanning, reqNow.Add(-2*time.Hour)),
		pkgRecord(reqID('c'), bid, pkgrequest.StateRunning, reqNow.Add(-time.Hour)),
	)
	before := folderState(t, dir)
	h := newReqHarness(t, dir)
	h.openTab()
	s := h.requests()

	h.keys("a")
	h.keys("x")
	if len(*h.ran) != 2 {
		t.Fatalf("%d hand-offs", len(*h.ran))
	}
	for i, verb := range []string{"approve", "reject"} {
		c := (*h.ran)[i]
		want := []string{h.exe, "packages", "pending", verb, reqID('a')}
		if !reflect.DeepEqual(c.cmd.Args, want) || c.cmd.Path != h.exe || c.name != "envmgr packages pending "+verb {
			t.Fatalf("hand-off %d: path %q args %q name %q", i, c.cmd.Path, c.cmd.Args, c.name)
		}
		// Never the TUI's stdout: the terminal file. Never started here.
		if c.cmd.Stdout != h.app.env.terminal || c.cmd.Stderr != h.app.env.terminal || c.cmd.Process != nil {
			t.Fatalf("hand-off %d: streams or started", i)
		}
		for _, l := range c.intro {
			if strings.Contains(l, reqID('a')) || strings.Contains(l, h.exe) {
				t.Fatalf("intro names the id or the path: %q", l)
			}
		}
	}
	// A planning request can be rejected, not approved; a running one
	// neither.
	*h.ran = nil
	h.keys("j", "a")
	if msg, isErr := s.Status(); len(*h.ran) != 0 || !isErr || msg != "only a request awaiting approval can be approved" {
		t.Fatalf("approve planning: %d runs, %q", len(*h.ran), msg)
	}
	h.keys("x")
	if len(*h.ran) != 1 || !reflect.DeepEqual((*h.ran)[0].cmd.Args, []string{h.exe, "packages", "pending", "reject", reqID('b')}) {
		t.Fatalf("reject planning: %v", *h.ran)
	}
	*h.ran = nil
	h.keys("j", "a", "x")
	if msg, _ := s.Status(); len(*h.ran) != 0 || msg != "a running request cannot be rejected" {
		t.Fatalf("running: %d runs, %q", len(*h.ran), msg)
	}

	// The hand-off ended: the list is read again (the command changed the
	// store meanwhile) and the status says how it ended.
	h.keys("k", "k")
	store := remote.PackagesStore(dir)
	store.Now = func() time.Time { return reqNow }
	if err := store.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		for i := range recs {
			if recs[i].ID == reqID('a') {
				recs[i].State, recs[i].Rev, recs[i].FinishedAt = pkgrequest.StateRejected, recs[i].Rev+1, now
			}
		}
		return recs, nil
	}); err != nil {
		t.Fatal(err)
	}
	before = folderState(t, dir)
	h.send(requestDoneMsg{verb: verbReject})
	// (That writer's sweep also closed the running request: no approval
	// holds the run lock, so it stopped unseen.)
	if got := shownIDs(s); !reflect.DeepEqual(got, []string{reqID('b')}) {
		t.Fatalf("after the hand-off: %v", got)
	}
	if msg, isErr := s.Status(); isErr || msg != "envmgr packages pending reject finished" {
		t.Fatalf("status %q", msg)
	}
	h.send(requestDoneMsg{verb: verbApprove, err: errors.New("boom")})
	if msg, isErr := s.Status(); !isErr || msg != "envmgr packages pending approve could not be run: boom" {
		t.Fatalf("status %q", msg)
	}
	if after := folderState(t, dir); !reflect.DeepEqual(before, after) {
		t.Fatal("the TUI changed the agent folder")
	}

	// No terminal or no own path: nothing is handed over.
	h.keys("r")
	h.app.env.terminal = nil
	*h.ran = nil
	h.keys("x")
	if msg, _ := s.Status(); len(*h.ran) != 0 || !strings.HasPrefix(msg, "nothing was run") {
		t.Fatalf("no terminal: %d runs, %q", len(*h.ran), msg)
	}
	h.app.env.executable = ""
	h.keys("x")
	if msg, _ := s.Status(); len(*h.ran) != 0 || msg != "nothing was run: envmgr cannot tell its own path" {
		t.Fatalf("no path: %q", msg)
	}
}

// The hand-off is a plain command of the own executable: the test binary
// never starts it (tea.Exec is captured), and it carries the argv only (the
// environment and folder are this process's).
func TestRequestsHandOffIsNeverExecutedInTests(t *testing.T) {
	dir, bid := reqEnv(t)
	seedRequests(t, dir, pkgRecord(reqID('d'), bid, pkgrequest.StateAwaitingApproval, reqNow.Add(-time.Hour)))
	h := newReqHarness(t, dir)
	h.openTab()
	h.keys("a")
	c := (*h.ran)[0].cmd
	if c.Process != nil || c.ProcessState != nil || c.Env != nil || c.Dir != "" {
		t.Fatalf("cmd %+v", c)
	}
}

func TestRequestsTabShowsNothingForAnUnreadableStore(t *testing.T) {
	dir, bid := reqEnv(t)
	seedRequests(t, dir, pkgRecord(reqID('7'), bid, pkgrequest.StateAwaitingApproval, reqNow.Add(-time.Hour)))
	path := filepath.Join(dir, pkgrequest.StoreFile)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"damaged":   "{nope",
		"newer":     `{"version": 9, "requests": []}`,
		"unknown":   `{"version": 1, "requests": [], "more": 1}`,
		"truncated": string(good[:len(good)-20]),
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		h := newReqHarness(t, dir)
		s := h.requests()
		h.openTab()
		v := h.view()
		if len(s.recs) != 0 || s.Title() != "Requests" || strings.Contains(v, reqID('7')[:8]) || !strings.Contains(v, "cannot be read") {
			t.Fatalf("%s: %d shown, title %q\n%s", name, len(s.recs), s.Title(), v)
		}
		if msg, isErr := s.Status(); !isErr || strings.Contains(msg, dir) {
			t.Fatalf("%s: status %q", name, msg)
		}
		h.keys("a", "x")
		if len(*h.ran) != 0 {
			t.Fatalf("%s: a hand-off without a request", name)
		}
		if b, _ := os.ReadFile(path); string(b) != content {
			t.Fatalf("%s: the store was rewritten", name)
		}
	}
	// A damaged binding shows nothing either.
	if err := os.WriteFile(path, good, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "parent.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newReqHarness(t, dir)
	if s := h.requests(); len(s.recs) != 0 || !s.readErr {
		t.Fatalf("damaged binding: %d shown", len(s.recs))
	}
}

func TestRequestsTabWithoutBindingOrAgentFolder(t *testing.T) {
	isolateHomes(t)
	dir, err := remote.AgentDir()
	if err != nil {
		t.Fatal(err)
	}
	h := newReqHarness(t, dir)
	h.openTab()
	if v := h.view(); !strings.Contains(v, "not joined to a parent") || h.requests().readErr {
		t.Fatalf("no binding:\n%s", v)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the TUI made the agent folder: %v", err)
	}
	// Without an agent folder there is no Requests tab.
	plain := newHarness(t, setupOpts{})
	if n := len(plain.app.screens); n != 2 {
		t.Fatalf("%d screens without AgentDir", n)
	}
}

// Opening the tab reads the store again (OnShow): a request stored after the
// TUI started, while another tab was open, is listed as soon as the Requests
// tab opens, and the badge counts it; leaving and opening the tab again
// shows the next one. Nothing else reads the store meanwhile.
func TestRequestsTabReadsTheStoreAgainWhenOpened(t *testing.T) {
	dir, bid := reqEnv(t)
	h := newReqHarness(t, dir)
	s := h.requests()
	if len(s.recs) != 0 || s.Title() != "Requests" {
		t.Fatalf("at start: %d shown, title %q", len(s.recs), s.Title())
	}
	seedRequests(t, dir, pkgRecord(reqID('e'), bid, pkgrequest.StateAwaitingApproval, reqNow.Add(-2*time.Hour)))
	h.keys("tab") // the Secrets tab: the Requests tab is not read
	if len(s.recs) != 0 {
		t.Fatal("the store was read before the Requests tab opened")
	}
	h.keys("tab")
	if h.app.active != 2 {
		t.Fatalf("active tab %d", h.app.active)
	}
	if got := shownIDs(s); !reflect.DeepEqual(got, []string{reqID('e')}) {
		t.Fatalf("opened: shown %v", got)
	}
	if v := h.view(); !strings.Contains(v, "Requests (1)") || !strings.Contains(v, reqID('e')[:8]) {
		t.Fatalf("opened:\n%s", v)
	}

	h.keys("tab") // back to Profiles
	seedRequests(t, dir, pkgRecord(reqID('f'), bid, pkgrequest.StateAwaitingApproval, reqNow.Add(-time.Hour)))
	if len(s.recs) != 1 {
		t.Fatal("the store was read while the tab was closed")
	}
	h.send(tea.KeyMsg{Type: tea.KeyShiftTab}) // straight to Requests
	if got := shownIDs(s); h.app.active != 2 || !reflect.DeepEqual(got, []string{reqID('e'), reqID('f')}) {
		t.Fatalf("opened again (tab %d): shown %v", h.app.active, got)
	}
	if v := h.view(); !strings.Contains(v, "Requests (2)") {
		t.Fatalf("opened again:\n%s", v)
	}
}

// A store that cannot be read at all (a folder where the request file
// belongs) shows nothing, the fixed status and no hand-off; neither the
// path nor the reading error reaches the screen, and nothing is written.
func TestRequestsTabShowsNothingForAStoreThatIsAFolder(t *testing.T) {
	dir, _ := reqEnv(t)
	path := filepath.Join(dir, pkgrequest.StoreFile)
	if err := os.MkdirAll(filepath.Join(path, "inside"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, readErr := remote.PackagesStore(dir).List()
	if readErr == nil {
		t.Fatal("the store's List read a folder")
	}
	before := folderState(t, dir)
	h := newReqHarness(t, dir)
	s := h.requests()
	h.openTab()
	h.keys("r")
	v := h.view()
	if len(s.recs) != 0 || !s.readErr || s.Title() != "Requests" || !strings.Contains(v, "The package requests on this machine cannot be read; none are shown.") {
		t.Fatalf("%d shown, title %q\n%s", len(s.recs), s.Title(), v)
	}
	msg, isErr := s.Status()
	if !isErr || msg != "the package requests on this machine cannot be read" {
		t.Fatalf("status %q", msg)
	}
	for _, leak := range []string{dir, path, pkgrequest.StoreFile, readErr.Error(), "inside"} {
		if strings.Contains(v, leak) || strings.Contains(msg, leak) {
			t.Fatalf("the screen shows %q", leak)
		}
	}
	h.keys("a", "x", "enter")
	if len(*h.ran) != 0 {
		t.Fatal("a hand-off without a request")
	}
	if after := folderState(t, dir); !reflect.DeepEqual(before, after) {
		t.Fatal("the TUI changed the agent folder")
	}
}
