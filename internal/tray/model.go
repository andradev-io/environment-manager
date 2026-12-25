// Package tray holds the Windows system tray app (app_windows.go) and its
// platform-independent parts: the menu model, the reaction to clicks and the
// icon bytes. The model is pure so it can be tested without a tray.
//
// The tray only writes the machine-wide selection (internal/selected); shells
// pick it up through the hook. It never touches other processes' environments
// or the registry's environment keys, and needs no admin rights. It never
// writes the hosts file either: "Apply hosts (asks for administrator)..."
// starts `envmgr hosts apply <profile>` through an explicit UAC prompt.
//
// Package requests (admin panel phase F): the tray also reads this machine's
// package request store, read-only, and shows an attention state while a
// request waits for approval. Its menu item only opens a visible console
// running `envmgr packages pending approve <id> --pause`, where the person
// reads the full review and answers; the tray itself never writes the store,
// never approves and never reaches the installer.
package tray

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/prompt"
)

// MaxProfiles is how many profiles the menu lists; the rest are reachable
// from the TUI ("N more: use the TUI").
const MaxProfiles = 40

// State is what the tray reads on every poll.
type State struct {
	Profiles      []string // profile names (any order)
	Selected      string   // selected profile, "" = none
	SelectedEnv   bool     // the selection includes the environment scope
	SelectedHosts bool     // the selection includes the hosts scope
	HostsApplied  string   // profile whose hosts are applied (hosts-applied.json), "" = none
	Autostart     bool     // "Start with Windows" is enabled
	LightTaskbar  bool     // the Windows taskbar uses the light theme (icon colors)

	// The package requests (phase F), as ReadRequests read them: the store's
	// records as stored (no sweep), the current binding's id ("" = no
	// binding, or it could not be read), the parent's label and the time of
	// the poll. Build shows as waiting only a record awaiting approval, of
	// this binding, before its expiresAt.
	Requests  []pkgrequest.Record
	BindingID string
	Parent    string
	Now       time.Time
}

// Slot is one profile entry in the menu (a fixed pool of MaxProfiles items
// that are shown, hidden and retitled as the profile list changes). Each
// profile item has a submenu: "Environment" and "Hosts" check items (the
// selected scopes) and "Apply hosts (asks for administrator)...".
type Slot struct {
	Visible bool
	Profile string
	Checked bool // the profile is selected (any scope)
	Env     bool // "Environment" is checked
	Hosts   bool // "Hosts" is checked
}

// Model is the full menu state.
type Model struct {
	Slots        [MaxProfiles]Slot
	More         string // title of the disabled "more" item, "" = hidden
	Empty        bool   // no profiles at all: show the "no profiles" item
	NoneChecked  bool   // "None (deactivate)" is checked
	Autostart    bool   // "Start with Windows" is checked
	Tooltip      string // icon tooltip
	HasSelection bool   // icon look: true = a profile is selected
	LightTaskbar bool   // icon look: light taskbar theme
	Retry        Retry  // "Retry in open shells"
	Attention    bool   // icon look: a package request waits for approval
	Pending      Pending
}

// Pending is the "Package request from <parent>: review..." item: shown
// while a package request waits for approval on this machine, and then
// naming the oldest such request (a fixed pool of one item).
type Pending struct {
	Visible bool
	Title   string
	Request string // the request id the item opens; a valid request id when Visible
}

// Retry is the state of "Retry in open shells": enabled only while an
// existing profile is selected for at least one scope, and then it carries
// that selection, which the click writes again unchanged.
type Retry struct {
	Enabled bool
	Profile string
	Env     bool
	Hosts   bool
}

// Fixed menu item titles.
const (
	TitleNone       = "None (deactivate)"
	TitleRetry      = "Retry in open shells"
	TitleEmpty      = "No profiles (create one with: envmgr set)"
	TitleEnv        = "Environment"
	TitleHosts      = "Hosts"
	TitleApplyHosts = "Apply hosts (asks for administrator)..."
	TitleOpenTUI    = "Open TUI"
	TitleOpenFolder = "Open profiles folder"
	TitleAutostart  = "Start with Windows"
	TitleQuit       = "Quit"
	// TitlePendingFallback is the pending item's title when the parent's
	// label is empty.
	TitlePendingFallback = "Package request: review..."
)

// MaxPendingTitle caps the pending item's title, in characters.
const MaxPendingTitle = 60

// PendingTitle is the pending item's title for the parent's label: "Package
// request from <parent>: review...", the label made printable
// (prompt.Printable) and cut so the whole title stays within MaxPendingTitle
// characters.
func PendingTitle(parent string) string {
	const head, tail, cut = "Package request from ", ": review...", "..."
	p := strings.TrimSpace(prompt.Printable(parent))
	if p == "" {
		return TitlePendingFallback
	}
	room := MaxPendingTitle - utf8.RuneCountInString(head) - utf8.RuneCountInString(tail)
	if r := []rune(p); len(r) > room {
		p = string(r[:room-len(cut)]) + cut
	}
	return head + p + tail
}

// WaitingRequests returns the records of recs that wait for approval on this
// machine at now, oldest first: awaiting_approval, of the binding bindingID
// (none when it is ""), before their expiresAt, with a valid request id. A
// record past its expiresAt is expired for the tray although only a writer's
// sweep stores that; one of another binding is never shown.
func WaitingRequests(recs []pkgrequest.Record, bindingID string, now time.Time) []pkgrequest.Record {
	if bindingID == "" {
		return nil
	}
	var out []pkgrequest.Record
	for _, r := range recs {
		if r.State == pkgrequest.StateAwaitingApproval && r.BindingID == bindingID &&
			now.Before(r.ExpiresAt) && pkgrequest.ValidRequestID(r.ID) {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ReceivedAt.Before(out[j].ReceivedAt) })
	return out
}

// Build computes the menu model for a state. Profiles are sorted; the
// selected profile is always listed (in place of the last slot when it would
// fall beyond the cap) so its check mark is visible.
func Build(st State) Model {
	names := append([]string(nil), st.Profiles...)
	sort.Strings(names)
	exists := false
	for _, n := range names {
		if n == st.Selected {
			exists = true
			break
		}
	}
	shown := names
	hidden := 0
	if len(names) > MaxProfiles {
		shown = append([]string(nil), names[:MaxProfiles]...)
		hidden = len(names) - MaxProfiles
		if exists {
			in := false
			for _, n := range shown {
				if n == st.Selected {
					in = true
					break
				}
			}
			if !in {
				shown[MaxProfiles-1] = st.Selected
			}
		}
	}
	m := Model{Autostart: st.Autostart, Empty: len(names) == 0, LightTaskbar: st.LightTaskbar}
	for i, n := range shown {
		sel := st.Selected != "" && n == st.Selected
		m.Slots[i] = Slot{Visible: true, Profile: n, Checked: sel, Env: sel && st.SelectedEnv, Hosts: sel && st.SelectedHosts}
	}
	if hidden > 0 {
		m.More = fmt.Sprintf("%d more: use the TUI", hidden)
	}
	switch {
	case st.Selected == "":
		m.NoneChecked = true
		m.Tooltip = "envmgr: none"
	case !exists:
		m.Tooltip = "envmgr: " + st.Selected + " (missing)"
	default:
		m.HasSelection = true
		if st.SelectedEnv || st.SelectedHosts {
			m.Retry = Retry{Enabled: true, Profile: st.Selected, Env: st.SelectedEnv, Hosts: st.SelectedHosts}
		}
		m.Tooltip = "envmgr: " + st.Selected
		switch {
		case st.SelectedEnv && st.SelectedHosts:
			m.Tooltip += " (env + hosts)"
		case st.SelectedHosts && !st.SelectedEnv:
			m.Tooltip += " (hosts only)"
		}
	}
	if st.HostsApplied != "" {
		m.Tooltip += "; hosts applied: " + st.HostsApplied
	}
	if waiting := WaitingRequests(st.Requests, st.BindingID, st.Now); len(waiting) > 0 {
		m.Attention = true
		m.Pending = Pending{Visible: true, Title: PendingTitle(st.Parent), Request: waiting[0].ID}
		if len(waiting) == 1 {
			m.Tooltip += "; 1 package request waiting"
		} else {
			m.Tooltip += fmt.Sprintf("; %d package requests waiting", len(waiting))
		}
	}
	return m
}

// Change names one element of the menu that differs between two models.
type Change struct {
	Slot int    // slot index, or -1 for a non-slot element
	What string // "slot", "more", "empty", "none", "retry", "autostart", "tooltip", "icon", "pending"
}

// Diff lists what must be updated to go from prev to next (nothing when the
// models are equal), so a poll that finds no change touches no menu item.
func Diff(prev, next Model) []Change {
	var out []Change
	for i := range next.Slots {
		if prev.Slots[i] != next.Slots[i] {
			out = append(out, Change{Slot: i, What: "slot"})
		}
	}
	add := func(cond bool, what string) {
		if cond {
			out = append(out, Change{Slot: -1, What: what})
		}
	}
	add(prev.More != next.More, "more")
	add(prev.Empty != next.Empty, "empty")
	add(prev.NoneChecked != next.NoneChecked, "none")
	add(prev.Retry.Enabled != next.Retry.Enabled, "retry")
	add(prev.Autostart != next.Autostart, "autostart")
	add(prev.Tooltip != next.Tooltip, "tooltip")
	add(prev.HasSelection != next.HasSelection || prev.LightTaskbar != next.LightTaskbar || prev.Attention != next.Attention, "icon")
	add(prev.Pending != next.Pending, "pending")
	return out
}

// AllChanges lists every element (used to push the first model in full).
func AllChanges() []Change {
	out := make([]Change, 0, MaxProfiles+8)
	for i := 0; i < MaxProfiles; i++ {
		out = append(out, Change{Slot: i, What: "slot"})
	}
	for _, w := range []string{"more", "empty", "none", "retry", "autostart", "tooltip", "icon", "pending"} {
		out = append(out, Change{Slot: -1, What: w})
	}
	return out
}

// TargetKind identifies a clicked menu item.
type TargetKind int

const (
	TargetEnv        TargetKind = iota // "Environment" in a profile's submenu
	TargetHosts                        // "Hosts" in a profile's submenu
	TargetApplyHosts                   // "Apply hosts (asks for administrator)..."
	TargetNone
	TargetRetry // "Retry in open shells"
	TargetOpenTUI
	TargetOpenFolder
	TargetAutostart
	TargetQuit
	TargetPending // "Package request from <parent>: review..."
)

// Target is a clicked item (Slot is the profile slot of the submenu targets).
type Target struct {
	Kind TargetKind
	Slot int
}

// ActionKind is what the app must do after a click.
type ActionKind int

const (
	ActNothing    ActionKind = iota
	ActSelect                // selected.SetScoped(Profile, {Env, Hosts})
	ActClear                 // selected.Clear()
	ActApplyHosts            // run `envmgr hosts apply Profile` elevated (explicit UAC prompt)
	ActOpenTUI
	ActOpenFolder
	ActSetAutostart // enable when Enable, else disable
	ActQuit
	ActRetry // selected.SetScoped(Profile, {Env, Hosts}) again: a new updatedAt, so following shells sync once more
	// ActOpenPending opens a visible console, as the person (never
	// elevated), running `envmgr packages pending approve Request --pause`.
	ActOpenPending
)

// Action is the reaction to a click.
type Action struct {
	Kind    ActionKind
	Profile string
	Enable  bool   // ActSetAutostart
	Env     bool   // ActSelect, ActRetry: environment scope
	Hosts   bool   // ActSelect, ActRetry: hosts scope
	Request string // ActOpenPending: the request id (32 lower-case hex)
}

// React maps a click on the menu shown for m to an action. "Environment" and
// "Hosts" toggle that scope of the profile (another profile starts from no
// scope); turning the last scope off clears the selection. "Hosts" only
// records the choice: writing the hosts file needs administrator rights, so
// it happens only through "Apply hosts (asks for administrator)...". "None"
// when nothing is selected does nothing. "Retry in open shells" rewrites the
// selection the menu shows, with the same scopes, and does nothing while it is
// disabled. React only reads m.
func React(m Model, t Target) Action {
	switch t.Kind {
	case TargetEnv, TargetHosts, TargetApplyHosts:
		if t.Slot < 0 || t.Slot >= MaxProfiles || !m.Slots[t.Slot].Visible {
			return Action{}
		}
		s := m.Slots[t.Slot]
		if t.Kind == TargetApplyHosts {
			return Action{Kind: ActApplyHosts, Profile: s.Profile}
		}
		env, hosts := s.Env, s.Hosts
		if t.Kind == TargetEnv {
			env = !env
		} else {
			hosts = !hosts
		}
		if !env && !hosts {
			return Action{Kind: ActClear}
		}
		return Action{Kind: ActSelect, Profile: s.Profile, Env: env, Hosts: hosts}
	case TargetNone:
		if m.NoneChecked {
			return Action{}
		}
		return Action{Kind: ActClear}
	case TargetRetry:
		r := m.Retry
		if !r.Enabled {
			return Action{}
		}
		return Action{Kind: ActRetry, Profile: r.Profile, Env: r.Env, Hosts: r.Hosts}
	case TargetOpenTUI:
		return Action{Kind: ActOpenTUI}
	case TargetOpenFolder:
		return Action{Kind: ActOpenFolder}
	case TargetAutostart:
		return Action{Kind: ActSetAutostart, Enable: !m.Autostart}
	case TargetQuit:
		return Action{Kind: ActQuit}
	case TargetPending:
		p := m.Pending
		if !p.Visible || !pkgrequest.ValidRequestID(p.Request) {
			return Action{}
		}
		return Action{Kind: ActOpenPending, Request: p.Request}
	}
	return Action{}
}

// Summary is a one-line description of the model for the debug log.
func (m Model) Summary() string {
	visible, checked, env, hosts := 0, "", false, false
	for _, s := range m.Slots {
		if s.Visible {
			visible++
			if s.Checked {
				checked, env, hosts = s.Profile, s.Env, s.Hosts
			}
		}
	}
	return fmt.Sprintf("tooltip=%q profiles=%d checked=%q env=%v hosts=%v none=%v retry=%v more=%q empty=%v autostart=%v icon_selected=%v icon_light=%v attention=%v pending=%v",
		m.Tooltip, visible, checked, env, hosts, m.NoneChecked, m.Retry.Enabled, m.More, m.Empty, m.Autostart, m.HasSelection, m.LightTaskbar, m.Attention, m.Pending.Visible)
}
