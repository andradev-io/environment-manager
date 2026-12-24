package tray

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Admin panel phase F, section 12 test group 12 (tray): the attention state
// for waiting package requests, the approval launcher and the read-only
// store read. No real tray icon, console, ShellExecute or wt: the launcher is
// injected and recorded.

var reqNow = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

const (
	bindA = "0123456789abcdef"
	bindB = "fedcba9876543210"
)

// reqID is a request id made of the hex digit d.
func reqID(d byte) string { return strings.Repeat(string(d), 32) }

// record is a valid store record in state, received at received.
func record(id, bid, state string, received time.Time) pkgrequest.Record {
	r := pkgrequest.Record{
		ID:          id,
		BindingID:   bid,
		Rev:         1,
		State:       state,
		Spec:        pkgrequest.Spec{Groups: []string{"dev"}},
		RequestedBy: pkgrequest.RequestedByAdmin,
		ReceivedAt:  received,
		ExpiresAt:   received.Add(pkgrequest.Expiry),
	}
	if state == pkgrequest.StateAwaitingApproval || state == pkgrequest.StateRunning {
		r.Rev = 2
		r.PlannedRev = 2
		r.PlannedAt = received.Add(time.Second)
		r.Plan = &pkgrequest.Plan{
			PlanID: strings.Repeat("a", 64),
			Items:  []pkgrequest.PlanItem{{Name: "git", Status: pkgrequest.StatusInstall, Manager: "winget", ID: "Git.Git"}},
			Steps:  pkgrequest.PlanSteps{Install: 1},
		}
	}
	if state == pkgrequest.StateRunning {
		r.Rev = 3
		r.ApprovedAt = received.Add(time.Minute)
	}
	return r
}

func TestBuildShowsWaitingPackageRequests(t *testing.T) {
	base := State{Profiles: []string{"dev"}, Selected: "dev", SelectedEnv: true, BindingID: bindA, Parent: "hub", Now: reqNow}
	plain := Build(base)
	if plain.Attention || plain.Pending.Visible || plain.Tooltip != "envmgr: dev" {
		t.Fatalf("no request: %+v", plain)
	}

	older, newer := reqNow.Add(-3*time.Hour), reqNow.Add(-time.Hour)
	cases := []struct {
		name    string
		recs    []pkgrequest.Record
		bid     string
		waiting int
		id      string
	}{
		{"none", nil, bindA, 0, ""},
		{"one", []pkgrequest.Record{record(reqID('1'), bindA, pkgrequest.StateAwaitingApproval, newer)}, bindA, 1, reqID('1')},
		{"two, the oldest opens", []pkgrequest.Record{
			record(reqID('2'), bindA, pkgrequest.StateAwaitingApproval, newer),
			record(reqID('3'), bindA, pkgrequest.StateAwaitingApproval, older),
		}, bindA, 2, reqID('3')},
		{"expired is not waiting", []pkgrequest.Record{record(reqID('4'), bindA, pkgrequest.StateAwaitingApproval, reqNow.Add(-pkgrequest.Expiry))}, bindA, 0, ""},
		{"other binding is not waiting", []pkgrequest.Record{record(reqID('5'), bindB, pkgrequest.StateAwaitingApproval, newer)}, bindA, 0, ""},
		{"no binding shows nothing", []pkgrequest.Record{record(reqID('6'), bindA, pkgrequest.StateAwaitingApproval, newer)}, "", 0, ""},
		{"planning and running are not waiting", []pkgrequest.Record{
			record(reqID('7'), bindA, pkgrequest.StatePlanning, newer),
			record(reqID('8'), bindA, pkgrequest.StateRunning, newer),
		}, bindA, 0, ""},
		{"expired and other binding beside one waiting", []pkgrequest.Record{
			record(reqID('9'), bindA, pkgrequest.StateAwaitingApproval, reqNow.Add(-25*time.Hour)),
			record(reqID('a'), bindB, pkgrequest.StateAwaitingApproval, older),
			record(reqID('b'), bindA, pkgrequest.StateAwaitingApproval, newer),
		}, bindA, 1, reqID('b')},
	}
	for _, tc := range cases {
		st := base
		st.Requests, st.BindingID = tc.recs, tc.bid
		m := Build(st)
		switch tc.waiting {
		case 0:
			if m.Attention || m.Pending != (Pending{}) || m.Tooltip != "envmgr: dev" {
				t.Errorf("%s: model %+v", tc.name, m)
			}
			if d := Diff(plain, m); len(d) != 0 {
				t.Errorf("%s: changes %v", tc.name, d)
			}
		default:
			want := "envmgr: dev; 1 package request waiting"
			if tc.waiting == 2 {
				want = "envmgr: dev; 2 package requests waiting"
			}
			if !m.Attention || m.Tooltip != want {
				t.Errorf("%s: attention %v tooltip %q", tc.name, m.Attention, m.Tooltip)
			}
			if m.Pending != (Pending{Visible: true, Title: "Package request from hub: review...", Request: tc.id}) {
				t.Errorf("%s: pending %+v", tc.name, m.Pending)
			}
			if d := Diff(plain, m); !reflect.DeepEqual(d, []Change{{-1, "tooltip"}, {-1, "icon"}, {-1, "pending"}}) {
				t.Errorf("%s: changes %v", tc.name, d)
			}
			if d := Diff(m, plain); !reflect.DeepEqual(d, []Change{{-1, "tooltip"}, {-1, "icon"}, {-1, "pending"}}) {
				t.Errorf("%s: changes back %v", tc.name, d)
			}
		}
	}
	// The attention state does not hide the hosts note.
	st := base
	st.HostsApplied = "dev"
	st.Requests = []pkgrequest.Record{record(reqID('1'), bindA, pkgrequest.StateAwaitingApproval, newer)}
	if m := Build(st); m.Tooltip != "envmgr: dev; hosts applied: dev; 1 package request waiting" {
		t.Fatalf("tooltip %q", m.Tooltip)
	}
	if n := len(AllChanges()); n != MaxProfiles+8 || AllChanges()[n-1] != (Change{-1, "pending"}) {
		t.Fatalf("AllChanges = %v", AllChanges()[MaxProfiles:])
	}
}

func TestPendingTitle(t *testing.T) {
	if got := PendingTitle("hub"); got != "Package request from hub: review..." {
		t.Fatalf("title %q", got)
	}
	for _, in := range []string{"", "   "} {
		if got := PendingTitle(in); got != TitlePendingFallback {
			t.Fatalf("empty label: %q", got)
		}
	}
	// Terminal escapes and line breaks never reach the menu.
	got := PendingTitle("evil\x1b[2J\nhub\u202e")
	if strings.ContainsAny(got, "\x1b\n\u202e") || !strings.HasPrefix(got, "Package request from evil") {
		t.Fatalf("not printable: %q", got)
	}
	// A long label is cut so the whole title stays within 60 characters.
	long := PendingTitle(strings.Repeat("é", 100))
	if n := utf8.RuneCountInString(long); n > MaxPendingTitle || !strings.HasSuffix(long, "...: review...") || !strings.HasPrefix(long, "Package request from éé") {
		t.Fatalf("long title (%d): %q", n, long)
	}
	exact := strings.Repeat("x", MaxPendingTitle-len("Package request from : review..."))
	if got := PendingTitle(exact); got != "Package request from "+exact+": review..." || utf8.RuneCountInString(got) != MaxPendingTitle {
		t.Fatalf("label that fits was cut: %q", got)
	}
}

func TestReactAndPerformOpenPending(t *testing.T) {
	st := State{Profiles: []string{"a"}, BindingID: bindA, Parent: "hub", Now: reqNow,
		Requests: []pkgrequest.Record{record(reqID('c'), bindA, pkgrequest.StateAwaitingApproval, reqNow.Add(-time.Hour))}}
	m := Build(st)
	act := React(m, Target{Kind: TargetPending})
	if act != (Action{Kind: ActOpenPending, Request: reqID('c')}) {
		t.Fatalf("react: %+v", act)
	}
	if got := React(Build(State{Profiles: []string{"a"}}), Target{Kind: TargetPending}); got != (Action{}) {
		t.Fatalf("hidden item: %+v", got)
	}
	bad := m
	bad.Pending.Request = strings.ToUpper(reqID('c'))
	if got := React(bad, Target{Kind: TargetPending}); got != (Action{}) {
		t.Fatalf("invalid id in the model: %+v", got)
	}

	var calls []string
	fx := Effects{
		ApplyHosts:  func(p string) error { calls = append(calls, "elevated "+p); return nil },
		OpenTUI:     func() error { calls = append(calls, "tui"); return nil },
		OpenPending: func(id string) error { calls = append(calls, "pending "+id); return nil },
	}
	if err := Perform(act, fx); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(calls, []string{"pending " + reqID('c')}) {
		t.Fatalf("calls %v", calls)
	}
	calls = nil
	for _, id := range []string{"", "abc", strings.ToUpper(reqID('d')), reqID('e') + "0", reqID('f')[:31] + ";", "../" + reqID('1')[3:]} {
		if err := Perform(Action{Kind: ActOpenPending, Request: id}, fx); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("id %q: %v", id, err)
		}
	}
	if len(calls) != 0 {
		t.Fatalf("an invalid id reached an effect: %v", calls)
	}
	if err := Perform(act, Effects{}); err == nil {
		t.Fatal("no effect: no error")
	}
}

func TestPendingHelpers(t *testing.T) {
	id := reqID('7')
	if got := WTPendingArgs(`C:\a;b\envmgr.exe`, id); !reflect.DeepEqual(got,
		[]string{"new-tab", "--title", "envmgr", `C:\a\;b\envmgr.exe`, "packages", "pending", "approve", id, "--pause"}) {
		t.Fatalf("wt: %q", got)
	}
	// The path is escaped exactly as WTArgs escapes it.
	for _, exe := range []string{`C:\x;y;z\envmgr.exe`, `C:\Program Files\envmgr\envmgr.exe`} {
		if a, b := WTPendingArgs(exe, id)[3], WTArgs(exe)[3]; a != b {
			t.Fatalf("wt path %q vs %q", a, b)
		}
	}
	if got := PowerShellPendingCommand(`C:\O'Neil\envmgr.exe`, id); got != `& 'C:\O''Neil\envmgr.exe' packages pending approve `+id+` --pause` {
		t.Fatalf("ps: %q", got)
	}
	// A typographic quote stays inside one literal, as in PowerShellTUICommand.
	for in, want := range map[string]string{
		"C:\\Users\\x\u2019;Write-Output INJECTED;#\\envmgr.exe": `& ('C:\Users\x' + [char]0x2019 + ';Write-Output INJECTED;#\envmgr.exe') packages pending approve ` + id + ` --pause`,
		"C:\\a\u2018b\u201ac\u201bd\\envmgr.exe":                 `& ('C:\a' + [char]0x2018 + 'b' + [char]0x201A + 'c' + [char]0x201B + 'd\envmgr.exe') packages pending approve ` + id + ` --pause`,
	} {
		got := PowerShellPendingCommand(in, id)
		if got != want {
			t.Fatalf("ps(%q):\n got %s\nwant %s", in, got, want)
		}
		if tui := PowerShellTUICommand(in); strings.TrimSuffix(tui, " tui") != strings.TrimSuffix(got, " packages pending approve "+id+" --pause") {
			t.Fatalf("ps(%q) quotes the path differently from PowerShellTUICommand", in)
		}
		for _, r := range got {
			if r > 0x7e {
				t.Fatalf("ps(%q) is not ASCII: %q", in, got)
			}
		}
	}
}

// launch records what OpenPendingApproval asks of the launcher.
type launch struct {
	env      map[string]string
	found    map[string]string
	startErr error
	calls    []string
	lookups  []string
}

func (l *launch) launcher() Launcher {
	return Launcher{
		Getenv: func(k string) string { return l.env[k] },
		LookPath: func(f string) (string, error) {
			l.lookups = append(l.lookups, f)
			if p, ok := l.found[f]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		},
		Start: func(p string, args []string) error {
			l.calls = append(l.calls, "start "+p+" "+strings.Join(args, "|"))
			return l.startErr
		},
		Console: func(p string, args []string) error {
			l.calls = append(l.calls, "console "+p+" "+strings.Join(args, "|"))
			return nil
		},
	}
}

func TestOpenPendingApprovalChoosesTheConsole(t *testing.T) {
	exe, id := `C:\envmgr\envmgr.exe`, reqID('9')
	both := map[string]string{"wt.exe": `C:\wt\wt.exe`, "powershell.exe": `C:\ps\powershell.exe`}
	wtCall := "start " + `C:\wt\wt.exe ` + strings.Join(WTPendingArgs(exe, id), "|")
	psCall := "console " + `C:\ps\powershell.exe ` + strings.Join([]string{"-NoLogo", "-Command", PowerShellPendingCommand(exe, id)}, "|")

	// ENVMGR_HOME unset and wt found: a Windows Terminal tab.
	l := &launch{found: both}
	if err := OpenPendingApproval(l.launcher(), exe, id); err != nil || !reflect.DeepEqual(l.calls, []string{wtCall}) {
		t.Fatalf("wt: %v %q", err, l.calls)
	}
	// wt does not start: PowerShell.
	l = &launch{found: both, startErr: errors.New("no")}
	if err := OpenPendingApproval(l.launcher(), exe, id); err != nil || !reflect.DeepEqual(l.calls, []string{wtCall, psCall}) {
		t.Fatalf("wt failed: %v %q", err, l.calls)
	}
	// No wt: PowerShell.
	l = &launch{found: map[string]string{"powershell.exe": `C:\ps\powershell.exe`}}
	if err := OpenPendingApproval(l.launcher(), exe, id); err != nil || !reflect.DeepEqual(l.calls, []string{psCall}) {
		t.Fatalf("no wt: %v %q", err, l.calls)
	}
	// ENVMGR_HOME set: wt is never looked up (its tab may not inherit it).
	l = &launch{env: map[string]string{"ENVMGR_HOME": `C:\test-home`}, found: both}
	if err := OpenPendingApproval(l.launcher(), exe, id); err != nil || !reflect.DeepEqual(l.calls, []string{psCall}) ||
		!reflect.DeepEqual(l.lookups, []string{"powershell.exe"}) {
		t.Fatalf("ENVMGR_HOME: %v %q %q", err, l.calls, l.lookups)
	}
	// No console program at all: an error, nothing started.
	l = &launch{env: map[string]string{"ENVMGR_HOME": `C:\h`}}
	if err := OpenPendingApproval(l.launcher(), exe, id); err == nil || len(l.calls) != 0 {
		t.Fatalf("nothing found: %v %q", err, l.calls)
	}
	// An id that is not 32 lower-case hex reaches neither helper nor the
	// launcher.
	for _, bad := range []string{"", reqID('1')[:31], reqID('1') + "1", strings.ToUpper(reqID('a')), reqID('1')[:31] + "g",
		reqID('1')[:30] + " x", reqID('1')[:31] + ";", "--pause" + reqID('1')[:25]} {
		l = &launch{found: both}
		if err := OpenPendingApproval(l.launcher(), exe, bad); !errors.Is(err, ErrInvalidRequest) || len(l.calls) != 0 || len(l.lookups) != 0 {
			t.Errorf("id %q: %v %q %q", bad, err, l.calls, l.lookups)
		}
	}
	// A launcher with a missing part starts nothing.
	if err := OpenPendingApproval(Launcher{}, exe, id); err == nil {
		t.Fatal("empty launcher: no error")
	}
}

// The approval console is never started through runElevated (ShellExecute
// runas): in app_windows.go runElevated is called once, in the ApplyHosts
// effect, and the OpenPending effect and the launcher never name it or
// ShellExecute.
func TestApprovalIsNeverElevated(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "app_windows.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	names := func(n ast.Node) map[string]int {
		out := map[string]int{}
		ast.Inspect(n, func(x ast.Node) bool {
			switch v := x.(type) {
			case *ast.Ident:
				out[v.Name]++
			case *ast.SelectorExpr:
				out[v.Sel.Name]++
			}
			return true
		})
		return out
	}
	var calls int
	ast.Inspect(f, func(x ast.Node) bool {
		if c, ok := x.(*ast.CallExpr); ok {
			if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "runElevated" {
				calls++
			}
		}
		return true
	})
	if calls != 1 {
		t.Fatalf("runElevated is called %d times in app_windows.go, want once (ApplyHosts)", calls)
	}
	var openPending, applyHosts ast.Node
	ast.Inspect(f, func(x ast.Node) bool {
		if kv, ok := x.(*ast.KeyValueExpr); ok {
			if k, ok := kv.Key.(*ast.Ident); ok {
				switch k.Name {
				case "OpenPending":
					openPending = kv.Value
				case "ApplyHosts":
					applyHosts = kv.Value
				}
			}
		}
		return true
	})
	if openPending == nil || applyHosts == nil {
		t.Fatal("the OpenPending or ApplyHosts effect is missing in app_windows.go")
	}
	if names(applyHosts)["runElevated"] != 1 {
		t.Fatal("ApplyHosts no longer starts the elevated apply")
	}
	op := names(openPending)
	if op["runElevated"] != 0 || op["ShellExecute"] != 0 || op["OpenPendingApproval"] != 1 {
		t.Fatalf("the OpenPending effect: %v", op)
	}
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == "windowsLauncher" {
			wl := names(fd)
			if wl["runElevated"] != 0 || wl["ShellExecute"] != 0 || wl["UTF16PtrFromString"] != 0 {
				t.Fatalf("windowsLauncher elevates: %v", wl)
			}
			return
		}
	}
	t.Fatal("windowsLauncher is missing in app_windows.go")
}

// isolate points every home and config folder at temp folders.
func isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	for _, k := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(k, t.TempDir())
	}
	return home
}

// bindAgent saves a binding to the parent label in agentDir and returns its
// binding id.
func bindAgent(t *testing.T, agentDir, label string) string {
	t.Helper()
	cred := make([]byte, remote.SecretBytes)
	if _, err := rand.Read(cred); err != nil {
		t.Fatal(err)
	}
	b := &remote.Binding{
		Parent:      label,
		Addr:        "127.0.0.1:7443",
		Fingerprint: strings.Repeat("ab", 32),
		Credential:  hex.EncodeToString(cred),
		Name:        "kid",
		Role:        remote.RoleReadWrite,
		EnrolledAt:  time.Now().UTC(),
	}
	if err := remote.SaveBinding(agentDir, b); err != nil {
		t.Fatal(err)
	}
	return pkgrequest.BindingIDOf(b.Credential)
}

// seed adds recs to the store of agentDir through Update, at now.
func seed(t *testing.T, agentDir string, now time.Time, recs ...pkgrequest.Record) {
	t.Helper()
	s := remote.PackagesStore(agentDir)
	s.Now = func() time.Time { return now }
	if err := s.Update(func(have []pkgrequest.Record, _ time.Time) ([]pkgrequest.Record, error) {
		return append(have, recs...), nil
	}); err != nil {
		t.Fatal(err)
	}
}

// snapshot is every file of dir with its size, time and content hash.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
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
			s := sha256.Sum256(b)
			h = hex.EncodeToString(s[:])
		}
		out[p] = info.ModTime().String() + " " + info.Mode().String() + " " + h
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReadRequestsReadsTheStoreAndWritesNothing(t *testing.T) {
	home := isolate(t)
	agentDir := AgentDirFor(home)
	if want, err := remote.AgentDir(); err != nil || want != agentDir {
		t.Fatalf("AgentDirFor(%s) = %s, remote.AgentDir = %s (%v)", home, agentDir, want, err)
	}

	// No binding: nothing to show, no error.
	var st State
	if err := ReadRequests(&st, agentDir, reqNow); err != nil || st.Requests != nil || st.BindingID != "" {
		t.Fatalf("no binding: %v %+v", err, st)
	}
	if err := ReadRequests(&st, "", reqNow); err != nil || st.Requests != nil {
		t.Fatalf("no folder: %v", err)
	}

	bid := bindAgent(t, agentDir, "hub\x1b[31m")
	seed(t, agentDir, reqNow,
		record(reqID('1'), bid, pkgrequest.StateAwaitingApproval, reqNow.Add(-2*time.Hour)),
		// expired at the time of the poll; only a writer's sweep stores that
		record(reqID('2'), bid, pkgrequest.StateAwaitingApproval, reqNow.Add(-pkgrequest.Expiry).Add(-time.Minute)),
		record(reqID('3'), bindB, pkgrequest.StateAwaitingApproval, reqNow.Add(-time.Hour)),
		record(reqID('4'), bid, pkgrequest.StateRunning, reqNow.Add(-3*time.Hour)),
	)
	before := snapshot(t, agentDir)
	for range 3 {
		if err := ReadRequests(&st, agentDir, reqNow); err != nil {
			t.Fatal(err)
		}
		m := Build(st)
		if len(st.Requests) != 4 || st.BindingID != bid || !m.Attention ||
			m.Pending.Request != reqID('1') || m.Pending.Title != `Package request from hub\x1b[31m: review...` ||
			!strings.HasSuffix(m.Tooltip, "; 1 package request waiting") {
			t.Fatalf("state %d records, binding %q, model %+v", len(st.Requests), st.BindingID, m)
		}
	}
	if after := snapshot(t, agentDir); !reflect.DeepEqual(before, after) {
		t.Fatalf("the tray changed the agent folder:\nbefore %v\nafter  %v", before, after)
	}

	// Damaged, newer or unreadable stores show nothing.
	storePath := filepath.Join(agentDir, pkgrequest.StoreFile)
	good, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"damaged":   "{not json",
		"newer":     `{"version": 2, "requests": []}`,
		"unknown":   `{"version": 1, "requests": [], "extra": true}`,
		"truncated": string(good[:len(good)/2]),
	} {
		if err := os.WriteFile(storePath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		st = State{Requests: []pkgrequest.Record{{}}, BindingID: "x"}
		err := ReadRequests(&st, agentDir, reqNow)
		if err == nil || st.Requests != nil || st.BindingID != "" || Build(st).Attention {
			t.Errorf("%s store: err %v, state %+v", name, err, st)
		}
		if err != nil && strings.Contains(err.Error(), agentDir) {
			t.Errorf("%s store: the error names a path", name)
		}
	}
	// A store that is a folder cannot be read.
	if err := os.Remove(storePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(storePath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ReadRequests(&st, agentDir, reqNow); err == nil || st.Requests != nil {
		t.Fatalf("unreadable store: %v %+v", err, st)
	}

	// A damaged binding shows nothing either.
	if err := os.WriteFile(filepath.Join(agentDir, "parent.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ReadRequests(&st, agentDir, reqNow); err == nil || st.Requests != nil || st.BindingID != "" {
		t.Fatalf("damaged binding: %v %+v", err, st)
	}
}

// A store of an earlier binding (the machine joined another parent since)
// shows nothing: its records are not this binding's.
func TestReadRequestsOfAnEarlierBindingShowsNothing(t *testing.T) {
	home := isolate(t)
	agentDir := AgentDirFor(home)
	old := bindAgent(t, agentDir, "old")
	seed(t, agentDir, reqNow, record(reqID('5'), old, pkgrequest.StateAwaitingApproval, reqNow.Add(-time.Hour)))
	bindAgent(t, agentDir, "new")
	var st State
	if err := ReadRequests(&st, agentDir, reqNow); err != nil {
		t.Fatal(err)
	}
	if m := Build(st); len(st.Requests) != 1 || m.Attention || m.Pending.Visible || strings.Contains(m.Tooltip, "package") {
		t.Fatalf("model %+v", m)
	}
}
