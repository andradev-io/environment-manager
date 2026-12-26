package tui

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/shell"
)

type mode int

const (
	modeNormal mode = iota
	modeFilter
	modeNewProfile
	modeEditKey
	modeEditValue
	modeConfirmDelete
	modeNotice
	modeEditHost   // hosts entry form (ip, names, comment)
	modeScope      // activate dialog: environment / hosts / both
	modeActivating // reading secrets / config-server variables (async, esc cancels)

	modeRefForm            // secret reference form (variable, path, field)
	modeRefPicker          // path picker (gopass ls --flat)
	modeRefChecking        // checking the form's path against the listing (async)
	modeRefConfirmUnlisted // "this path is not in gopass; save it anyway?"
	modeRefConfirmReplace  // "API_KEY has a stored value; replace it?"
)

type pane int

const (
	paneList pane = iota
	paneVars
)

// notice is the box shown instead of exiting when stdout is a terminal.
type notice struct {
	title   string
	lines   []string
	oneLine string // the exact command offered for copying
}

// profilesScreen lists profiles (left) and the selected profile's details
// (right): its Variables and Hosts sections (tab switches them when the
// right pane is focused).
type profilesScreen struct {
	env *env

	names   []string // every profile, sorted
	visible []string // names matching the filter
	cursor  int      // index in visible
	focus   pane

	current   profile.Profile // selected profile, loaded from the store (never resolved)
	keys      []string        // current.Vars and current.Secrets keys, sorted
	varCursor int
	loadErr   error

	section    section // Variables or Hosts in the right pane
	hostCursor int     // index in current.Hosts

	reveal bool
	mode   mode
	filter string

	filterInput textinput.Model
	nameInput   textinput.Model
	keyInput    textinput.Model
	valueInput  textinput.Model

	hostIP      textinput.Model
	hostNames   textinput.Model
	hostComment textinput.Model
	hostField   int    // focused field of the hosts entry form
	hostOrig    string // IP of the entry being edited ("" = new entry)

	refVar       textinput.Model
	refPath      textinput.Model
	refField     textinput.Model
	pickerFilter textinput.Model
	ref          refForm

	notice notice

	act *activation // the running activation (modeActivating), else nil

	status    string
	statusErr bool
}

func newProfilesScreen(e *env) *profilesScreen {
	s := &profilesScreen{env: e}
	st := e.styles
	s.filterInput = st.newInput("/", 64)
	s.nameInput = st.newInput("name: ", 64)
	s.keyInput = st.newInput("variable: ", 128)
	s.valueInput = st.newInput("value: ", 0)
	s.hostIP = st.newInput("ip: ", 64)
	s.hostNames = st.newInput("hostnames: ", 0)
	s.hostComment = st.newInput("comment: ", hostCommentMax)
	s.refVar = st.newInput("variable: ", 128)
	s.refPath = st.newInput("gopass path: ", 1024)
	s.refField = st.newInput("field (empty = password, first line): ", 256)
	s.pickerFilter = st.newInput("filter: ", 256)
	s.reload("")
	return s
}

func (s *profilesScreen) Title() string { return "Profiles" }

// OnShow implements Shower: the profiles are read again when the tab is
// shown.
func (s *profilesScreen) OnShow() tea.Cmd {
	s.reload("")
	return nil
}

func (s *profilesScreen) Capturing() bool { return s.mode != modeNormal }

func (s *profilesScreen) Status() (string, bool) {
	if s.status != "" {
		return s.status, s.statusErr
	}
	if s.mode != modeNormal {
		return "", false
	}
	if s.env.shellErr != nil {
		return "Your shell cannot run activation code: use envmgr run <profile> -- <shell>", false
	}
	if s.env.stdoutTTY {
		return "To activate from here, start the TUI as: " + s.wrapTUI(), false
	}
	return "enter activates the selected profile and exits; the code goes to your shell", false
}

func (s *profilesScreen) wrapTUI() string {
	return WrapCommand(s.env.kind, s.env.command+" tui --shell "+string(s.env.kind))
}

func (s *profilesScreen) setStatus(msg string, isErr bool) {
	s.status, s.statusErr = msg, isErr
}

// selected returns the highlighted profile name, or "".
func (s *profilesScreen) selected() string {
	if s.cursor >= 0 && s.cursor < len(s.visible) {
		return s.visible[s.cursor]
	}
	return ""
}

// selectedVar returns the highlighted variable name, or "".
func (s *profilesScreen) selectedVar() string {
	if s.varCursor >= 0 && s.varCursor < len(s.keys) {
		return s.keys[s.varCursor]
	}
	return ""
}

// reload re-reads the profile list and selects want (or keeps the current
// selection when want is "").
func (s *profilesScreen) reload(want string) {
	if want == "" {
		want = s.selected()
	}
	names, err := s.env.store.List()
	if err != nil {
		s.setStatus("cannot list profiles: "+err.Error(), true)
		names = []string{}
	}
	s.names = names
	s.applyFilter(want)
}

// applyFilter recomputes the visible names and keeps want selected when it is
// visible.
func (s *profilesScreen) applyFilter(want string) {
	s.visible = s.visible[:0]
	f := strings.ToLower(s.filter)
	for _, n := range s.names {
		if f == "" || strings.Contains(strings.ToLower(n), f) {
			s.visible = append(s.visible, n)
		}
	}
	idx := -1
	for i, n := range s.visible {
		if n == want {
			idx = i
		}
	}
	if idx >= 0 {
		s.cursor = idx
	}
	s.clampCursor()
	s.loadSelected()
}

func (s *profilesScreen) clampCursor() {
	if s.cursor >= len(s.visible) {
		s.cursor = len(s.visible) - 1
	}
	if s.cursor < 0 {
		s.cursor = 0
	}
}

// loadSelected reads the selected profile from the store.
func (s *profilesScreen) loadSelected() {
	prev := s.current.Name
	s.current, s.keys, s.loadErr = profile.Profile{}, nil, nil
	name := s.selected()
	if name == "" {
		s.varCursor = 0
		return
	}
	p, err := s.env.store.Get(name)
	if err != nil {
		s.loadErr = err
		s.current = profile.Profile{Name: name}
		s.varCursor = 0
		return
	}
	s.current = p
	for k := range p.Vars {
		s.keys = append(s.keys, k)
	}
	for k := range p.Secrets {
		s.keys = append(s.keys, k)
	}
	sort.Strings(s.keys)
	if prev != name {
		s.varCursor = 0
		s.hostCursor = 0
	}
	s.hostCursor = clamp(s.hostCursor, 0, len(p.Hosts)-1)
	if s.varCursor >= len(s.keys) {
		s.varCursor = len(s.keys) - 1
	}
	if s.varCursor < 0 {
		s.varCursor = 0
	}
}

// Update implements Screen.
func (s *profilesScreen) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case activationDoneMsg:
		return s, s.finishActivation(msg)
	case activationTickMsg:
		return s, s.updateActivationTick(msg)
	case refListedMsg:
		return s, s.finishRefListed(msg)
	case refPathsMsg:
		return s, s.finishPaths(msg)
	}
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		return s, s.updateInputs(msg)
	}
	switch s.mode {
	case modeActivating:
		return s, s.updateActivating(km)
	case modeRefForm:
		return s, s.updateRefForm(km)
	case modeRefPicker:
		return s, s.updatePicker(km)
	case modeRefChecking:
		return s, s.updateRefChecking(km)
	case modeRefConfirmUnlisted:
		return s, s.updateRefConfirmUnlisted(km)
	case modeRefConfirmReplace:
		return s, s.updateRefConfirmReplace(km)
	case modeFilter:
		return s, s.updateFilter(km)
	case modeNewProfile:
		return s, s.updateNewProfile(km)
	case modeEditKey, modeEditValue:
		return s, s.updateEditVar(km)
	case modeConfirmDelete:
		return s, s.updateConfirmDelete(km)
	case modeNotice:
		return s, s.updateNotice(km)
	case modeEditHost:
		return s, s.updateEditHost(km)
	case modeScope:
		return s, s.updateScope(km)
	}
	return s, s.updateNormal(km)
}

// updateInputs forwards non-key messages (paste results, ...) to the focused
// input.
func (s *profilesScreen) updateInputs(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch s.mode {
	case modeFilter:
		s.filterInput, cmd = s.filterInput.Update(msg)
	case modeNewProfile:
		s.nameInput, cmd = s.nameInput.Update(msg)
	case modeEditKey:
		s.keyInput, cmd = s.keyInput.Update(msg)
	case modeEditValue:
		s.valueInput, cmd = s.valueInput.Update(msg)
	case modeEditHost:
		in := s.hostInputs()[s.hostField]
		*in, cmd = in.Update(msg)
	case modeRefForm:
		in := s.refInputs()[s.ref.focus]
		*in, cmd = in.Update(msg)
	case modeRefPicker:
		s.pickerFilter, cmd = s.pickerFilter.Update(msg)
	}
	return cmd
}

func (s *profilesScreen) updateNormal(km tea.KeyMsg) tea.Cmd {
	s.setStatus("", false)
	switch km.String() {
	case "up", "k":
		s.move(-1)
	case "down", "j":
		s.move(1)
	case "home", "g":
		s.move(-1 << 30)
	case "end", "G":
		s.move(1 << 30)
	case "left", "h":
		s.focus = paneList
	case "right", "l":
		if s.selected() != "" {
			s.focus = paneVars
		}
	case "tab", "shift+tab":
		if s.focus == paneVars {
			s.toggleSection()
		}
	case "enter", "a":
		return s.activate()
	case "d":
		return s.deactivate()
	case "n":
		s.mode = modeNewProfile
		s.nameInput.Reset()
		return s.nameInput.Focus()
	case "e":
		if s.section == sectionHosts {
			return s.startEditHost()
		}
		return s.startEdit()
	case "x":
		if s.section == sectionHosts {
			s.deleteHost()
			return nil
		}
		s.deleteVar()
	case "s":
		if s.section == sectionHosts {
			s.setStatus("references belong to Variables (tab)", true)
			return nil
		}
		return s.startRefForm()
	case "D":
		if s.selected() == "" {
			s.setStatus("no profile selected", true)
			return nil
		}
		s.mode = modeConfirmDelete
	case "r":
		s.reveal = !s.reveal
	case "/":
		s.mode = modeFilter
		s.filterInput.SetValue(s.filter)
		s.filterInput.CursorEnd()
		return s.filterInput.Focus()
	}
	return nil
}

func (s *profilesScreen) move(delta int) {
	if s.focus == paneVars && s.section == sectionHosts {
		s.hostCursor = clamp(s.hostCursor+delta, 0, len(s.current.Hosts)-1)
		return
	}
	if s.focus == paneVars {
		s.varCursor = clamp(s.varCursor+delta, 0, len(s.keys)-1)
		return
	}
	if len(s.visible) == 0 {
		return
	}
	n := clamp(s.cursor+delta, 0, len(s.visible)-1)
	if n != s.cursor {
		s.cursor = n
		s.loadSelected()
	}
}

func clamp(v, lo, hi int) int {
	if v > hi {
		v = hi
	}
	if v < lo {
		v = lo
	}
	return v
}

func (s *profilesScreen) updateFilter(km tea.KeyMsg) tea.Cmd {
	switch km.String() {
	case "enter":
		s.mode = modeNormal
		s.filterInput.Blur()
		return nil
	case "esc":
		s.mode = modeNormal
		s.filterInput.Blur()
		s.filter = ""
		s.applyFilter(s.selected())
		return nil
	}
	var cmd tea.Cmd
	s.filterInput, cmd = s.filterInput.Update(km)
	if v := s.filterInput.Value(); v != s.filter {
		s.filter = v
		s.cursor = 0
		s.applyFilter("")
	}
	return cmd
}

func (s *profilesScreen) updateNewProfile(km tea.KeyMsg) tea.Cmd {
	switch km.String() {
	case "esc":
		s.mode = modeNormal
		s.nameInput.Blur()
		s.setStatus("", false)
		return nil
	case "enter":
		name := strings.TrimSpace(s.nameInput.Value())
		if err := s.createProfile(name); err != nil {
			s.setStatus(err.Error(), true)
			return nil
		}
		s.mode = modeNormal
		s.nameInput.Blur()
		s.setStatus(fmt.Sprintf("created profile %q", name), false)
		return nil
	}
	var cmd tea.Cmd
	s.nameInput, cmd = s.nameInput.Update(km)
	return cmd
}

// createProfile validates name and saves an empty profile.
func (s *profilesScreen) createProfile(name string) error {
	if !profile.ValidName(name) {
		return fmt.Errorf("invalid profile name %q (letters, digits, '_', '.', '-'; must start with a letter or digit)", name)
	}
	// Checked and created under one lock, so a profile created meanwhile
	// (with references, say) is never overwritten.
	err := s.env.store.WithLock(func(l profile.Locked) error {
		if _, err := l.Get(name); err == nil {
			return fmt.Errorf("profile %q already exists", name)
		} else if !errors.Is(err, profile.ErrNotFound) {
			return err
		}
		return l.Save(profile.Profile{Name: name, Vars: map[string]string{}})
	})
	if err != nil {
		return err
	}
	// Make sure the new profile is visible.
	if s.filter != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(s.filter)) {
		s.filter = ""
	}
	s.focus = paneList
	s.reload(name)
	return nil
}

func (s *profilesScreen) startEdit() tea.Cmd {
	if s.selected() == "" {
		s.setStatus("no profile selected; press n to create one", true)
		return nil
	}
	if s.loadErr != nil {
		s.setStatus(fmt.Sprintf("profile %q cannot be read: %v", s.selected(), s.loadErr), true)
		return nil
	}
	if k := s.selectedVar(); s.focus == paneVars && s.isReference(k) {
		return s.startRefForm()
	}
	s.keyInput.Reset()
	s.valueInput.Reset()
	if s.focus == paneVars {
		if k := s.selectedVar(); k != "" {
			s.keyInput.SetValue(k)
			s.valueInput.SetValue(s.current.Vars[k])
		}
	}
	s.keyInput.CursorEnd()
	s.valueInput.CursorEnd()
	s.mode = modeEditKey
	s.valueInput.Blur()
	return s.keyInput.Focus()
}

func (s *profilesScreen) updateEditVar(km tea.KeyMsg) tea.Cmd {
	switch km.String() {
	case "esc":
		s.mode = modeNormal
		s.keyInput.Blur()
		s.valueInput.Blur()
		s.setStatus("", false)
		return nil
	case "tab", "shift+tab", "up", "down":
		return s.switchEditField()
	case "enter":
		if s.mode == modeEditKey {
			if err := checkVarName(strings.TrimSpace(s.keyInput.Value())); err != nil {
				s.setStatus(err.Error(), true)
				return nil
			}
			return s.switchEditField()
		}
		key := strings.TrimSpace(s.keyInput.Value())
		if err := s.saveVar(key, s.valueInput.Value()); err != nil {
			s.setStatus(err.Error(), true)
			return nil
		}
		s.mode = modeNormal
		s.keyInput.Blur()
		s.valueInput.Blur()
		msg := fmt.Sprintf("set %s in profile %q", key, s.current.Name)
		if s.current.Name == s.env.activeName {
			msg += "; it is active: activate it again to apply"
		}
		s.setStatus(msg, false)
		return nil
	}
	s.setStatus("", false)
	var cmd tea.Cmd
	if s.mode == modeEditKey {
		s.keyInput, cmd = s.keyInput.Update(km)
	} else {
		s.valueInput, cmd = s.valueInput.Update(km)
	}
	return cmd
}

func (s *profilesScreen) switchEditField() tea.Cmd {
	if s.mode == modeEditKey {
		s.mode = modeEditValue
		s.keyInput.Blur()
		return s.valueInput.Focus()
	}
	s.mode = modeEditKey
	s.valueInput.Blur()
	return s.keyInput.Focus()
}

// checkVarName applies the same rules as "envmgr set".
func checkVarName(key string) error {
	if !profile.ValidVar(key) {
		return fmt.Errorf("invalid variable name %q (letters, digits and '_'; must not start with a digit)", key)
	}
	if shell.Reserved(key) {
		return fmt.Errorf("variable %q uses the reserved ENVMGR_ prefix", key)
	}
	return nil
}

// isReference reports whether key is a secret reference of the shown profile.
func (s *profilesScreen) isReference(key string) bool {
	_, ok := s.current.Secrets[key]
	return ok
}

// referencePointer says how to change a reference instead of setting a
// literal over it. Short, as the status line is one line.
func (s *profilesScreen) referencePointer(key string) string {
	return fmt.Sprintf("%s is a reference; press s to change it, or x to delete it first", key)
}

// saveVar sets a literal. A reference of the same name (in any case) is
// refused rather than silently replaced: the check and the write happen under
// one lock.
func (s *profilesScreen) saveVar(key, value string) error {
	if err := checkVarName(key); err != nil {
		return err
	}
	name := s.selected()
	if name == "" {
		return errors.New("no profile selected")
	}
	err := s.env.store.WithLock(func(l profile.Locked) error {
		p, err := l.Get(name)
		if err != nil && !errors.Is(err, profile.ErrNotFound) {
			return err
		}
		if ref := referenceNamed(p, key); ref != "" {
			return errors.New(s.referencePointer(ref))
		}
		return l.SetVar(name, key, value)
	})
	if err != nil {
		return err
	}
	s.loadSelected()
	for i, k := range s.keys {
		if k == key {
			s.varCursor = i
		}
	}
	s.focus = paneVars
	return nil
}

// referenceNamed returns the reference of p whose name equals key in any case,
// or "".
func referenceNamed(p profile.Profile, key string) string {
	for k := range p.Secrets {
		if strings.EqualFold(k, key) {
			return k
		}
	}
	return ""
}

func (s *profilesScreen) deleteVar() {
	if s.focus != paneVars {
		s.setStatus("select a variable first (right or l)", true)
		return
	}
	key := s.selectedVar()
	if key == "" {
		s.setStatus("no variable selected", true)
		return
	}
	if err := s.env.store.UnsetVar(s.current.Name, key); err != nil {
		s.setStatus(err.Error(), true)
		return
	}
	name, what := s.current.Name, key
	if s.isReference(key) {
		what = "the reference " + key
	}
	s.loadSelected()
	if len(s.keys) == 0 {
		s.focus = paneList
	}
	s.setStatus(fmt.Sprintf("removed %s from profile %q", what, name), false)
}

func (s *profilesScreen) updateConfirmDelete(km tea.KeyMsg) tea.Cmd {
	switch km.String() {
	case "y", "Y":
		name := s.selected()
		s.mode = modeNormal
		if err := s.env.store.Delete(name); err != nil {
			s.setStatus(err.Error(), true)
			return nil
		}
		s.focus = paneList
		s.reload("")
		s.setStatus(fmt.Sprintf("deleted profile %q", name), false)
	case "n", "N", "esc", "q":
		s.mode = modeNormal
		s.setStatus("", false)
	}
	return nil
}

// activate activates the selected profile's environment, or opens the scope
// dialog (environment / hosts / both) when the profile has hosts entries.
func (s *profilesScreen) activate() tea.Cmd {
	name := s.selected()
	if name == "" {
		s.setStatus("no profile selected; press n to create one", true)
		return nil
	}
	if p, err := s.env.store.Get(name); err == nil && len(p.Hosts) > 0 {
		s.mode = modeScope
		s.setStatus("", false)
		return nil
	}
	return s.activateEnv()
}

// activateEnv ends the program with the environment activation code. A
// profile with secret references or a config-server source is resolved
// asynchronously first (startActivation); others are rendered at once.
func (s *profilesScreen) activateEnv() tea.Cmd {
	name := s.selected()
	if name == "" {
		s.setStatus("no profile selected; press n to create one", true)
		return nil
	}
	p, ok := s.loadForActivation(name)
	if !ok {
		return nil
	}
	// Nothing would evaluate the code: read no secret, show the command.
	if s.env.stdoutTTY {
		s.showNotice("Activate "+name, s.useCommand(name))
		return nil
	}
	if needsResolve(p) {
		return s.startActivation(p, false)
	}
	return s.finish(name, p, false, "")
}

func (s *profilesScreen) useCommand(name string) string {
	return s.env.command + " use " + name + " --shell " + string(s.env.kind)
}

// loadForActivation reads the profile to activate. cmd refuses a profile with
// secret references before anything is read (see shell.RefuseCmdSecrets).
func (s *profilesScreen) loadForActivation(name string) (profile.Profile, bool) {
	p, err := s.env.store.Get(name)
	if err != nil {
		s.setStatus(fmt.Sprintf("profile %q: %v", name, err), true)
		return profile.Profile{}, false
	}
	if s.env.shellErr != nil {
		s.showActivationError(name, shell.ForProfile(s.env.shellErr, name), "Run a command with the profile instead:", s.env.command+" run "+name+" -- <command>")
		return profile.Profile{}, false
	}
	if err := shell.RefuseCmdSecrets(s.env.kind, p); err != nil {
		s.showActivationError(name, err, "Run a command with the profile instead:", s.env.command+" run "+name+" -- <command>")
		return profile.Profile{}, false
	}
	return p, true
}

// showSecretsError offers the use command only when a read where gopass may
// prompt could succeed; otherwise the reference or the secret needs fixing.
// warnings are the resolver's notices (stale cache, skipped keys), shown
// under the error.
func (s *profilesScreen) showSecretsError(name string, err *resolve.SecretsError, warnings string) {
	if secrets.PromptMayHelp(err.Err) {
		s.showActivationError(name, err, "To let gopass ask for a passphrase, run this in your shell:", WrapCommand(s.env.kind, s.useCommand(name)))
		s.notice.lines = append(s.notice.lines, "", "To check the references (gopass may ask):", "  "+s.env.command+" secrets check "+name+" --decrypt")
	} else {
		s.showActivationError(name, err, "Fix the cause above, then activate again. To list the references:", s.env.command+" profile show "+name)
	}
	if w := strings.TrimRight(warnings, "\n"); w != "" {
		s.notice.lines = append(s.notice.lines, "")
		for _, l := range strings.Split(w, "\n") {
			s.notice.lines = append(s.notice.lines, printable(l))
		}
	}
}

// showActivationError explains in a box (the error may be long) why name was
// not activated, and offers cmdline for copying.
func (s *profilesScreen) showActivationError(name string, err error, advice, cmdline string) {
	s.notice = notice{
		title:   "Cannot activate " + name,
		lines:   []string{printable(err.Error()), "", "Nothing was changed. " + advice, "  " + cmdline},
		oneLine: cmdline,
	}
	s.mode = modeNotice
	s.setStatus("", false)
}

func (s *profilesScreen) deactivate() tea.Cmd {
	st := shell.ReadState(s.env.lookup)
	if !st.Active() {
		s.setStatus("no active profile", true)
		return nil
	}
	if s.env.shellErr != nil {
		s.setStatus(s.env.shellErr.Error(), true)
		return nil
	}
	code, err := shell.Deactivate(s.env.kind, s.env.lookup)
	if err != nil {
		s.setStatus(err.Error(), true)
		return nil
	}
	if s.env.stdoutTTY {
		s.showNotice("Deactivate", s.env.command+" deactivate --shell "+string(s.env.kind))
		return nil
	}
	msg := "envmgr: deactivated"
	if st.Profile != "" {
		msg = fmt.Sprintf("envmgr: deactivated profile %q", st.Profile)
	}
	return exitCmd(Result{Action: ActionDeactivate, Profile: st.Profile, Code: code, Message: msg})
}

// showNotice explains why nothing can be activated from an uncaptured stdout
// and offers the exact one-liner.
func (s *profilesScreen) showNotice(title, cmdline string) {
	one := WrapCommand(s.env.kind, cmdline)
	s.notice = notice{
		title: title,
		lines: []string{
			"stdout is a terminal, so no shell would evaluate the code; nothing was changed.",
			"",
			"Run this in your shell:",
			"  " + one,
			"",
			"Or start the TUI so it can activate on exit:",
			"  " + s.wrapTUI(),
		},
		oneLine: one,
	}
	s.mode = modeNotice
	s.setStatus("", false)
}

func (s *profilesScreen) updateNotice(km tea.KeyMsg) tea.Cmd {
	switch km.String() {
	case "c", "y":
		if s.env.copy == nil {
			s.setStatus("copying is not available here; select the command with the mouse", true)
			return nil
		}
		err := s.env.copy(s.notice.oneLine)
		switch {
		case errors.Is(err, ErrCopiedViaTerminal):
			s.mode = modeNormal
			s.setStatus(err.Error()+": "+s.notice.oneLine, false)
		case err != nil:
			s.setStatus("copy failed: "+err.Error(), true)
		default:
			s.mode = modeNormal
			s.setStatus("copied: "+s.notice.oneLine, false)
		}
	case "esc", "enter", "q", "n":
		s.mode = modeNormal
		s.setStatus("", false)
	}
	return nil
}

// ShortHelp implements Screen.
func (s *profilesScreen) ShortHelp() []Hint {
	switch s.mode {
	case modeFilter:
		return []Hint{{"enter", "keep filter"}, {"esc", "clear filter"}}
	case modeNewProfile:
		return []Hint{{"enter", "create"}, {"esc", "cancel"}}
	case modeEditKey, modeEditValue:
		return []Hint{{"enter", "next/save"}, {"tab", "switch field"}, {"esc", "cancel"}}
	case modeConfirmDelete:
		return []Hint{{"y", "delete"}, {"n", "cancel"}}
	case modeNotice:
		return []Hint{{"c", "copy command"}, {"esc", "close"}}
	case modeEditHost:
		return []Hint{{"enter", "next/save"}, {"tab", "switch field"}, {"esc", "cancel"}}
	case modeScope:
		return []Hint{{"e", "environment"}, {"h", "hosts"}, {"b", "both"}, {"esc", "cancel"}}
	case modeActivating:
		return []Hint{{"esc", "cancel"}, {"ctrl+c", "quit"}}
	case modeRefForm:
		return []Hint{{"enter", "next/save"}, {"tab", "switch field"}, {"ctrl+l", "pick a path"}, {"esc", "cancel"}}
	case modeRefPicker:
		return []Hint{{"enter", "pick"}, {"up/down", "move"}, {"type", "filter"}, {"esc", "back"}}
	case modeRefChecking:
		return []Hint{{"esc", "back"}, {"ctrl+c", "quit"}}
	case modeRefConfirmUnlisted:
		return []Hint{{"y", "save anyway"}, {"n", "back"}}
	case modeRefConfirmReplace:
		return []Hint{{"y", "replace"}, {"n", "keep the value"}}
	}
	reveal := "reveal"
	if s.reveal {
		reveal = "mask"
	}
	edit, del := Hint{"e", "edit var"}, Hint{"x", "del var"}
	if s.section == sectionHosts {
		edit, del = Hint{"e", "edit host"}, Hint{"x", "del host"}
	}
	hints := []Hint{
		{"enter", "activate"}, {"d", "deactivate"}, {"j/k", "move"}, {"h/l", "pane"},
		{"n", "new"}, edit, del,
	}
	if s.section == sectionVars {
		hints = append(hints, Hint{"s", "secret ref"})
	}
	hints = append(hints, Hint{"D", "del profile"}, Hint{"r", reveal}, Hint{"/", "filter"})
	if s.focus == paneVars {
		hints = append(hints, Hint{"tab", "vars/hosts"})
	}
	return hints
}

// FullHelp implements Screen.
func (s *profilesScreen) FullHelp() []Hint {
	return []Hint{
		{"up/down, j/k", "move in the focused pane"},
		{"left/right, h/l", "focus profiles / variables"},
		{"enter, a", "activate the selected profile (exits, prints shell code); a profile with hosts entries asks: e environment, h hosts (written by envmgr, needs an elevated terminal), b both"},
		{"tab, shift+tab", "with the right pane focused: switch Variables / Hosts"},
		{"d", "deactivate the active profile (exits, prints shell code)"},
		{"n", "new profile"},
		{"e", "edit the selected variable or hosts entry, or add one (Hosts: ip, hostnames, comment); on a secret reference it opens the reference form"},
		{"s", "secret reference: add one, or point the selected variable at a gopass path (variable, path, field; ctrl+l picks a path). envmgr only reads secrets; create them with gopass"},
		{"x", "delete the selected variable, secret reference or hosts entry"},
		{"D", "delete the selected profile (asks y/n)"},
		{"r", "reveal / mask values"},
		{"/", "filter profiles (enter keeps, esc clears)"},
	}
}

// View implements Screen.
func (s *profilesScreen) View(w, h int) string {
	st := s.env.styles
	var bottom []string
	switch s.mode {
	case modeFilter:
		s.filterInput.Width = w - 3
		bottom = []string{s.filterInput.View()}
	case modeNewProfile:
		s.nameInput.Width = w - 8
		bottom = []string{st.PaneTitle.Render("New profile"), s.nameInput.View()}
	case modeEditKey, modeEditValue:
		s.keyInput.Width = w - 12
		s.valueInput.Width = w - 9
		if s.reveal {
			s.valueInput.EchoMode = textinput.EchoNormal
		} else {
			s.valueInput.EchoMode = textinput.EchoPassword
		}
		bottom = []string{
			st.PaneTitle.Render(fmt.Sprintf("Set variable in %q", s.current.Name)),
			s.keyInput.View(), s.valueInput.View(),
		}
	case modeConfirmDelete:
		bottom = []string{st.Error.Render(fmt.Sprintf("Delete profile %q? (y/n)", s.selected()))}
	case modeEditHost:
		s.hostIP.Width = w - 6
		s.hostNames.Width = w - 13
		s.hostComment.Width = w - 11
		bottom = []string{
			st.PaneTitle.Render(fmt.Sprintf("Hosts entry in %q", s.current.Name)),
			s.hostIP.View(), s.hostNames.View(), s.hostComment.View(),
		}
	case modeScope:
		bottom = []string{
			st.PaneTitle.Render(fmt.Sprintf("Activate %q", s.selected())),
			"e/enter environment   h hosts (writes the hosts file)   b both   esc cancel",
		}
	case modeNotice:
		return s.noticeView(w, h)
	case modeActivating:
		return s.activatingView(w, h)
	case modeRefPicker:
		return s.pickerView(w, h)
	case modeRefForm, modeRefChecking, modeRefConfirmUnlisted, modeRefConfirmReplace:
		var urgent []string
		bottom, urgent = s.refFormLines(w)
		bottom = append(bottom, urgent...)
		if h-len(bottom) < 3 {
			// Too short for panes: the progress or question first, so it
			// is never cut, then as much of the form as fits.
			form := bottom[:len(bottom)-len(urgent)]
			if len(urgent) > h {
				urgent = urgent[len(urgent)-h:] // keep the end: "(y/n)"
			}
			all := append(append([]string{}, urgent...), form...)
			for i := range all {
				all[i] = fit(all[i], w)
			}
			return block(all, w, h)
		}
	}
	for i := range bottom {
		bottom[i] = fit(bottom[i], w)
	}
	paneH := h - len(bottom)
	if paneH < 3 {
		// Too short for panes: show only the prompt.
		return block(bottom, w, h)
	}
	panes := s.panesView(w, paneH)
	if len(bottom) == 0 {
		return panes
	}
	return panes + "\n" + block(bottom, w, len(bottom))
}

func (s *profilesScreen) panesView(w, h int) string {
	if w < MinWidth {
		// Narrow: only the focused pane.
		if s.focus == paneVars {
			return s.detailPane(w, h, true)
		}
		return s.listPane(w, h, true)
	}
	lw := w / 3
	if lw > 32 {
		lw = 32
	}
	left := s.listPane(lw, h, s.focus == paneList)
	right := s.detailPane(w-lw, h, s.focus == paneVars)
	return lipgloss.JoinHorizontal(lipgloss.Top, left, right)
}

// framed draws lines in a bordered pane of exactly w x h cells.
func (s *profilesScreen) framed(lines []string, w, h int, focused bool) string {
	st := s.env.styles.Pane
	if focused {
		st = s.env.styles.PaneFocused
	}
	return st.Render(block(lines, w-2, h-2))
}

func (s *profilesScreen) listPane(w, h int, focused bool) string {
	st := s.env.styles
	iw, rows := w-2, h-3
	title := fmt.Sprintf("Profiles (%d)", len(s.names))
	if s.filter != "" {
		title = fmt.Sprintf("Profiles %d/%d /%s", len(s.visible), len(s.names), s.filter)
	}
	lines := []string{st.PaneTitle.Render(fit(title, iw))}
	if len(s.visible) == 0 {
		msg := "no profiles; press n"
		if s.filter != "" {
			msg = "no match"
		}
		lines = append(lines, st.Dim.Render(fit(msg, iw)))
	}
	start, end := window(len(s.visible), s.cursor, rows)
	for i := start; i < end; i++ {
		name := s.visible[i]
		mark := "  "
		if i == s.cursor {
			mark = "> "
		}
		act := " "
		if name == s.env.activeName {
			act = "*"
		}
		text := fit(mark+act+name, iw)
		switch {
		case i == s.cursor:
			text = st.Selected.Render(text)
		case name == s.env.activeName:
			text = st.Active.Render(text)
		}
		lines = append(lines, text)
	}
	return s.framed(lines, w, h, focused)
}

// detailPane draws the selected profile: title, the Variables / Hosts
// section line, then the rows of the current section.
func (s *profilesScreen) detailPane(w, h int, focused bool) string {
	st := s.env.styles
	iw, rows := w-2, h-4
	name := s.selected()
	var lines []string
	switch {
	case name == "":
		lines = []string{st.PaneTitle.Render("Variables"), st.Dim.Render(fit("no profile selected", iw))}
		return s.framed(lines, w, h, focused)
	case s.loadErr != nil:
		lines = []string{st.PaneTitle.Render(fit(name, iw))}
		for _, l := range wrapLines("cannot read profile: "+s.loadErr.Error(), iw) {
			lines = append(lines, st.Error.Render(l))
		}
		return s.framed(lines, w, h, focused)
	}
	title := fmt.Sprintf("%s (%d variables)", name, len(s.keys))
	if name == s.env.activeName {
		title += " active"
	}
	if s.reveal {
		title += " [revealed]"
	}
	lines = []string{st.PaneTitle.Render(fit(title, iw)), s.sectionTabs(iw)}
	if s.section == sectionHosts {
		lines = append(lines, s.hostsLines(iw, rows, focused)...)
		return s.framed(lines, w, h, focused)
	}
	if len(s.keys) == 0 {
		lines = append(lines, st.Dim.Render(fit("no variables; press e to add one", iw)))
	}
	kw := 0
	for _, k := range s.keys {
		if len(k) > kw {
			kw = len(k)
		}
	}
	if limit := iw / 2; kw > limit {
		kw = limit
	}
	start, end := window(len(s.keys), s.varCursor, rows)
	for i := start; i < end; i++ {
		k := s.keys[i]
		v := s.shownValue(k)
		mark := "  "
		sel := focused && i == s.varCursor
		if sel {
			mark = "> "
		}
		keyText := pad(fit(k, kw), kw)
		line := mark + keyText + "  "
		rest := iw - lipgloss.Width(line)
		if sel {
			line = st.Selected.Render(line) + fit(v, rest)
		} else {
			line = mark + st.Key.Render(keyText) + "  " + st.Dim.Render(fit(v, rest))
		}
		lines = append(lines, line)
	}
	return s.framed(lines, w, h, focused)
}

// shownValue is the value column of variable k: a reference is shown as
// "-> gopass path" whether values are revealed or not (it names the secret,
// it is not its value, which the TUI never has); a literal is masked unless
// revealed.
func (s *profilesScreen) shownValue(k string) string {
	if ref, ok := s.current.Secrets[k]; ok {
		return printable("-> " + ref.Describe())
	}
	if s.reveal {
		return printable(s.current.Vars[k])
	}
	return maskedValue
}

func (s *profilesScreen) noticeView(w, h int) string {
	return renderNotice(s.env.styles, s.notice, "c copy the command   esc close", w, h)
}

// renderNotice draws n in a centred box, or as plain wrapped lines when the
// box does not fit. The lines must already be escaped.
func renderNotice(st Styles, n notice, footer string, w, h int) string {
	iw := w - 4 // border + padding
	if iw < 10 {
		iw = w
	}
	lines := []string{st.PaneTitle.Render(n.title)}
	for _, l := range n.lines {
		lines = append(lines, wrapLines(l, iw)...)
	}
	lines = append(lines, "", st.Dim.Render(footer))
	box := st.Notice.Width(iw + 2).Render(strings.Join(lines, "\n"))
	if lipgloss.Height(box) > h || lipgloss.Width(box) > w {
		return block(lines, w, h)
	}
	return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, box)
}
