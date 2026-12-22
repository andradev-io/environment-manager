package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/profileops"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
)

// Secret references in the Profiles screen (phase 2, E2): a form to add or
// change a reference, a path picker fed by `gopass ls --flat` (never
// decrypts), and the confirmations before saving. envmgr only reads secrets;
// the form stores a gopass path and an optional field, never a value.
//
// Profiles written from another machine are refused: the store refuses a
// reference on them (profile.RemoteWrittenError) unless the values were
// accepted, and accepting is only offered by `envmgr secrets ref
// --accept-parent-values` after its review (or, for a profile whose
// config-server source the parent set, by `envmgr config accept`: G3-21).
// The TUI never calls SetSecretAccepted.

// Fields of the reference form.
const (
	refFieldVar = iota
	refFieldPath
	refFieldField
	refFieldCount
)

// errChangedMeanwhile: what the save would replace is not what the user
// confirmed (the profile changed on disk while a confirmation was open).
var errChangedMeanwhile = errors.New("profile changed meanwhile; try again")

// sameNames are the literals and references a reference for one variable
// replaces (names equal ignoring case; profile.SameVariable).
type sameNames struct{ literals, refs []string }

func sameNamesOf(p profile.Profile, key string) sameNames {
	l, r := p.SameVariable(key)
	return sameNames{literals: l, refs: r}
}

func (a sameNames) equal(b sameNames) bool {
	return slices.Equal(a.literals, b.literals) && slices.Equal(a.refs, b.refs)
}

// refListedMsg is the result of checking the form's path against the
// listing. It never holds the path.
type refListedMsg struct {
	gen    uint64
	listed bool // the path is a secret
	folder bool // the path is a folder of secrets
	status secretcheck.StoreStatus
}

// refPathsMsg is the listing for the path picker.
type refPathsMsg struct {
	gen    uint64
	paths  []string
	status secretcheck.StoreStatus
}

// refPicker is the path picker's state.
type refPicker struct {
	loading bool
	all     []string // names from gopass, raw (escape before drawing)
	shown   []string // all, filtered
	cursor  int
	problem string // why there are no names (already escaped)
}

// refForm is the reference form's state (besides its inputs).
type refForm struct {
	profile  string    // the profile being edited
	focus    int       // focused field
	job      *job      // running listing check or picker load
	question []string  // the open confirmation, already escaped
	expect   sameNames // what the save replaces, as confirmed
	picker   refPicker
}

func (s *profilesScreen) refInputs() []*textinput.Model {
	return []*textinput.Model{&s.refVar, &s.refPath, &s.refField}
}

// startRefForm opens the reference form: for the highlighted variable when
// the variables pane is focused (prefilled from a reference; a literal gives
// only its name, never its value), empty otherwise.
func (s *profilesScreen) startRefForm() tea.Cmd {
	name := s.selected()
	if name == "" {
		s.setStatus("no profile selected; press n to create one", true)
		return nil
	}
	if s.loadErr != nil {
		s.setStatus(fmt.Sprintf("profile %q cannot be read: %v", name, s.loadErr), true)
		return nil
	}
	key := ""
	if s.focus == paneVars {
		key = s.selectedVar()
	}
	if s.current.RemoteWritten {
		s.showRemoteRefusal(name, key, parentSource(s.current))
		return nil
	}
	if ref, ok := s.current.Secrets[key]; ok && (!safeText(ref.Path) || !safeText(ref.Field)) {
		// The input would change or hide those characters.
		s.setStatus(fmt.Sprintf("%s points at %s, which holds control or invisible characters the form cannot show; change it with: %s secrets ref %s %s <path> (or delete it with x)",
			key, printable(ref.Describe()), s.env.command, name, key), true)
		return nil
	}
	for _, in := range s.refInputs() {
		in.Reset()
		in.Blur()
	}
	s.refVar.SetValue(key)
	if ref, ok := s.current.Secrets[key]; ok {
		s.refPath.SetValue(ref.Path)
		s.refField.SetValue(ref.Field)
	}
	for _, in := range s.refInputs() {
		in.CursorEnd()
	}
	s.ref = refForm{profile: name}
	s.mode = modeRefForm
	s.setStatus("", false)
	return s.focusRefField(refFieldVar)
}

func (s *profilesScreen) focusRefField(f int) tea.Cmd {
	ins := s.refInputs()
	for _, in := range ins {
		in.Blur()
	}
	s.ref.focus = (f + refFieldCount) % refFieldCount
	return ins[s.ref.focus].Focus()
}

// formRef is the reference the form describes.
func (s *profilesScreen) formRef() profile.SecretRef {
	return profile.SecretRef{Provider: profile.ProviderGopass, Path: s.refPath.Value(), Field: s.refField.Value()}
}

// checkRefField validates the field being left. Errors never repeat the
// path (it may be a secret pasted by mistake).
func (s *profilesScreen) checkRefField() error {
	switch s.ref.focus {
	case refFieldVar:
		return checkVarName(strings.TrimSpace(s.refVar.Value()))
	case refFieldPath:
		return checkRefPath(s.refPath.Value())
	}
	return checkRef(s.formRef())
}

func checkRefPath(path string) error {
	return checkRef(profile.SecretRef{Provider: profile.ProviderGopass, Path: path})
}

func checkRef(r profile.SecretRef) error {
	if err := r.Validate(); err != nil {
		return fmt.Errorf("invalid reference: %s", printable(err.Error()))
	}
	return nil
}

func (s *profilesScreen) updateRefForm(km tea.KeyMsg) tea.Cmd {
	switch km.String() {
	case "esc":
		s.closeRefForm()
		s.setStatus("", false)
		return nil
	case "ctrl+l":
		return s.openPicker()
	case "tab", "down":
		return s.focusRefField(s.ref.focus + 1)
	case "shift+tab", "up":
		return s.focusRefField(s.ref.focus - 1)
	case "enter":
		if err := s.checkRefField(); err != nil {
			s.setStatus(err.Error(), true)
			return nil
		}
		if s.ref.focus < refFieldCount-1 {
			return s.focusRefField(s.ref.focus + 1)
		}
		return s.startRefSave()
	}
	if !inputSafe(km) {
		s.setStatus(refusedInput, true)
		return nil
	}
	s.setStatus("", false)
	var cmd tea.Cmd
	in := s.refInputs()[s.ref.focus]
	*in, cmd = in.Update(km)
	return cmd
}

func (s *profilesScreen) closeRefForm() {
	s.env.jobs.cancel(s.ref.job)
	s.ref.job = nil
	s.ref.question = nil
	s.mode = modeNormal
	for _, in := range s.refInputs() {
		in.Blur()
	}
	s.pickerFilter.Blur()
}

// backToRefForm returns from a confirmation or the picker to the form.
func (s *profilesScreen) backToRefForm(focus int) tea.Cmd {
	if s.ref.job != nil {
		s.env.holdEsc() // esc cancelled a check: pressing it again must not quit
	}
	s.env.jobs.cancel(s.ref.job)
	s.ref.job = nil
	s.ref.question = nil
	s.pickerFilter.Blur()
	s.mode = modeRefForm
	return s.focusRefField(focus)
}

// startRefSave validates the whole form, then checks the path against the
// gopass listing in the background (cancellable with esc).
func (s *profilesScreen) startRefSave() tea.Cmd {
	key := strings.TrimSpace(s.refVar.Value())
	if err := checkVarName(key); err != nil {
		s.setStatus(err.Error(), true)
		return s.focusRefField(refFieldVar)
	}
	ref := s.formRef()
	if err := checkRef(ref); err != nil {
		s.setStatus(err.Error(), true)
		return nil
	}
	p, cmd, ok := s.refTarget()
	if !ok {
		return cmd
	}
	if p.RemoteWritten {
		s.closeRefForm()
		s.showRemoteRefusal(p.Name, key, parentSource(p))
		return nil
	}
	checker, path := s.env.checker, ref.Path
	jb, cmd := s.env.jobs.start(func(ctx context.Context, gen uint64) tea.Msg {
		paths, st := secretcheck.Paths(ctx, checker)
		msg := refListedMsg{gen: gen, status: st}
		folder := strings.TrimSuffix(path, "/") + "/"
		for _, name := range paths {
			if name == path {
				msg.listed = true
			}
			if strings.HasPrefix(name, folder) {
				msg.folder = true
			}
		}
		return msg
	})
	s.ref.job = jb
	s.mode = modeRefChecking
	s.setStatus("", false)
	return cmd
}

// refTarget reads the profile the form edits. When it is gone the form
// closes; when it cannot be read the form is shown again (from any step:
// checking, a question) with the error. Either way the status says so,
// nothing was saved and ok is false.
func (s *profilesScreen) refTarget() (p profile.Profile, cmd tea.Cmd, ok bool) {
	p, err := s.env.store.Get(s.ref.profile)
	switch {
	case errors.Is(err, profile.ErrNotFound):
		s.closeRefForm()
		s.reload("")
		s.setStatus(fmt.Sprintf("profile %q was deleted meanwhile; nothing was saved", s.ref.profile), true)
		return profile.Profile{}, nil, false
	case err != nil:
		cmd := s.backToRefForm(refFieldVar)
		// The store's error names the profile already.
		s.setStatus("cannot read the profile: "+printable(err.Error())+"; nothing was saved", true)
		return profile.Profile{}, cmd, false
	}
	return p, nil, true
}

func (s *profilesScreen) updateRefChecking(km tea.KeyMsg) tea.Cmd {
	if km.String() != "esc" {
		return nil
	}
	cmd := s.backToRefForm(refFieldPath)
	s.setStatus("path check cancelled; nothing was saved", false)
	return cmd
}

// finishRefListed takes the listing check. A path that is not listed, or
// that could not be checked, needs a yes before it is saved: a secret pasted
// into the path field would otherwise end up in the profile file. The
// question never repeats the path.
func (s *profilesScreen) finishRefListed(msg refListedMsg) tea.Cmd {
	if s.mode != modeRefChecking || s.ref.job == nil || s.ref.job.gen != msg.gen {
		return nil
	}
	s.ref.job = nil
	if msg.listed {
		return s.confirmReplaceOrSave()
	}
	var why string
	switch {
	case msg.status.State == secretcheck.Ready && msg.folder:
		why = "this path is a folder in gopass, not a secret"
	case msg.status.State == secretcheck.Ready:
		why = "this path is not in gopass"
	default:
		why = "this path could not be checked: " + printable(secretcheck.Hint(msg.status))
	}
	if strings.Contains(s.refPath.Value(), `\`) {
		why += `; gopass paths use "/" between folders, not "\"`
	}
	s.ref.question = []string{why + "; save it anyway? (y/n)"}
	s.mode = modeRefConfirmUnlisted
	return nil
}

func (s *profilesScreen) updateRefConfirmUnlisted(km tea.KeyMsg) tea.Cmd {
	switch km.String() {
	case "y", "Y":
		s.ref.question = nil
		return s.confirmReplaceOrSave()
	case "n", "N", "esc", "q":
		cmd := s.backToRefForm(refFieldPath)
		s.setStatus("nothing was saved; fix the path, or press ctrl+l to pick one", false)
		return cmd
	}
	return nil
}

// confirmReplaceOrSave asks before a stored value (a literal of the same
// name, also differing only by case) is deleted; otherwise it saves.
func (s *profilesScreen) confirmReplaceOrSave() tea.Cmd {
	p, cmd, ok := s.refTarget()
	if !ok {
		return cmd
	}
	key := strings.TrimSpace(s.refVar.Value())
	s.ref.expect = sameNamesOf(p, key)
	if len(s.ref.expect.literals) == 0 {
		return s.writeRef()
	}
	lits := strings.Join(s.ref.expect.literals, ", ")
	q := fmt.Sprintf("%s has a stored value; replace it with the reference? The value is deleted. (y/n)", lits)
	if !slices.Equal(s.ref.expect.literals, []string{key}) {
		q = fmt.Sprintf("%s has a stored value (names differing only by case are one variable); replace it with the reference %s? The value is deleted. (y/n)", lits, key)
	}
	s.ref.question = []string{q}
	s.mode = modeRefConfirmReplace
	return nil
}

func (s *profilesScreen) updateRefConfirmReplace(km tea.KeyMsg) tea.Cmd {
	switch km.String() {
	case "y", "Y":
		s.ref.question = nil
		return s.writeRef()
	case "n", "N", "esc", "q":
		cmd := s.backToRefForm(refFieldVar)
		s.setStatus("nothing was changed", false)
		return cmd
	}
	return nil
}

// writeRef saves the reference under the store lock, only when what it
// replaces is still what was confirmed. The store refuses a profile written
// from another machine.
func (s *profilesScreen) writeRef() tea.Cmd {
	name, key, ref, expect := s.ref.profile, strings.TrimSpace(s.refVar.Value()), s.formRef(), s.ref.expect
	fromParent := false
	err := s.env.store.WithLock(func(l profile.Locked) error {
		p, err := l.Get(name)
		if err != nil {
			return err
		}
		fromParent = parentSource(p)
		if !sameNamesOf(p, key).equal(expect) {
			return errChangedMeanwhile
		}
		return l.SetSecret(name, key, ref)
	})
	switch {
	case errors.Is(err, profile.ErrRemoteWritten):
		s.closeRefForm()
		s.showRemoteRefusal(name, key, fromParent)
		return nil
	case errors.Is(err, profile.ErrNotFound):
		s.closeRefForm()
		s.reload("")
		s.setStatus(fmt.Sprintf("profile %q was deleted meanwhile; nothing was saved", name), true)
		return nil
	case err != nil:
		cmd := s.backToRefForm(refFieldVar)
		s.setStatus(printable(err.Error()), true)
		return cmd
	}
	s.closeRefForm()
	s.loadSelected()
	for i, k := range s.keys {
		if k == key {
			s.varCursor = i
		}
	}
	s.focus, s.section = paneVars, sectionVars
	s.setStatus(savedRefMessage(name, key, expect, name == s.env.activeName), false)
	return nil
}

// savedRefMessage confirms a save without repeating the path.
func savedRefMessage(name, key string, replaced sameNames, active bool) string {
	msg := fmt.Sprintf("saved the reference %s in profile %q", key, name)
	for _, l := range replaced.literals {
		if l == key {
			msg += "; its stored value was deleted"
		} else {
			msg += fmt.Sprintf("; removed the literal %s", l)
		}
	}
	for _, r := range replaced.refs {
		if r != key {
			msg += fmt.Sprintf("; removed the reference %s", r)
		}
	}
	if active {
		msg += "; it is active: activate it again to apply"
	}
	return msg
}

// showRemoteRefusal explains why no reference is added to a profile written
// from another machine and offers the CLI command, which shows the values to
// review and how to accept them.
func (s *profilesScreen) showRemoteRefusal(name, key string, fromParent bool) {
	if fromParent {
		// --accept-parent-values is refused for such a profile (G3-21).
		cmdline := s.env.command + " config accept " + name
		s.notice = notice{
			title: "No reference added to " + name,
			lines: []string{
				printable((&profile.RemoteWrittenError{Profile: name}).Error()) + ".",
				"",
				printable((&profileops.ParentSourceError{Profile: name}).Error()) + ". Review and accept them in your shell:",
				"  " + printable(cmdline),
			},
			oneLine: cmdline,
		}
		s.mode = modeNotice
		s.setStatus("", false)
		return
	}
	if key == "" {
		key = "<VAR>"
	}
	cmdline := s.env.command + " secrets ref " + name + " " + key + " <path>"
	s.notice = notice{
		title: "No reference added to " + name,
		lines: []string{
			printable((&profile.RemoteWrittenError{Profile: name}).Error()) + ".",
			"",
			"A variable such as a proxy (HTTPS_PROXY), a URL, PATH or NODE_OPTIONS, or a hosts entry, can send the secret to another machine. The TUI does not accept such values. Review them in your shell: this command lists them and says how to accept them:",
			"  " + cmdline,
		},
		oneLine: cmdline,
	}
	s.mode = modeNotice
	s.setStatus("", false)
}

// parentSource reports a config-server source the parent set.
func parentSource(p profile.Profile) bool { return p.Source != nil && p.SourceFromParent }

// openPicker loads the secret names in the background and shows them.
func (s *profilesScreen) openPicker() tea.Cmd {
	checker := s.env.checker
	jb, cmd := s.env.jobs.start(func(ctx context.Context, gen uint64) tea.Msg {
		paths, st := secretcheck.Paths(ctx, checker)
		return refPathsMsg{gen: gen, paths: paths, status: st}
	})
	s.ref.job = jb
	s.ref.picker = refPicker{loading: true}
	for _, in := range s.refInputs() {
		in.Blur()
	}
	s.pickerFilter.Reset()
	s.mode = modeRefPicker
	s.setStatus("", false)
	return tea.Batch(cmd, s.pickerFilter.Focus())
}

func (s *profilesScreen) finishPaths(msg refPathsMsg) tea.Cmd {
	if s.mode != modeRefPicker || s.ref.job == nil || s.ref.job.gen != msg.gen {
		return nil
	}
	s.ref.job = nil
	pk := &s.ref.picker
	pk.loading = false
	if msg.status.State == secretcheck.Ready {
		pk.all = msg.paths
		if len(pk.all) == 0 {
			pk.problem = "the gopass store has no secrets yet; create them with gopass"
		}
	} else {
		pk.problem = printable(secretcheck.Hint(msg.status))
	}
	s.filterPicker()
	return nil
}

func (s *profilesScreen) filterPicker() {
	pk := &s.ref.picker
	f := strings.ToLower(s.pickerFilter.Value())
	pk.shown = pk.shown[:0]
	for _, n := range pk.all {
		if f == "" || strings.Contains(strings.ToLower(n), f) {
			pk.shown = append(pk.shown, n)
		}
	}
	pk.cursor = clamp(pk.cursor, 0, len(pk.shown)-1)
}

func (s *profilesScreen) updatePicker(km tea.KeyMsg) tea.Cmd {
	pk := &s.ref.picker
	switch km.String() {
	case "esc":
		return s.backToRefForm(refFieldPath)
	case "enter":
		if len(pk.shown) == 0 {
			return nil
		}
		if name := pk.shown[pk.cursor]; !safeText(name) {
			// The input would change or hide those characters, and the
			// saved path would not be the secret's name.
			s.setStatus(printable(name)+" holds control or invisible characters, so it cannot be picked here; rename the secret in gopass", true)
			return nil
		}
		s.refPath.SetValue(pk.shown[pk.cursor])
		s.refPath.CursorEnd()
		return s.backToRefForm(refFieldPath)
	case "up", "ctrl+p":
		pk.cursor = clamp(pk.cursor-1, 0, len(pk.shown)-1)
		return nil
	case "down", "ctrl+n":
		pk.cursor = clamp(pk.cursor+1, 0, len(pk.shown)-1)
		return nil
	case "home":
		pk.cursor = 0
		return nil
	case "end":
		pk.cursor = clamp(len(pk.shown)-1, 0, len(pk.shown)-1)
		return nil
	}
	if !inputSafe(km) {
		s.setStatus(refusedInput, true)
		return nil
	}
	s.setStatus("", false)
	var cmd tea.Cmd
	before := s.pickerFilter.Value()
	s.pickerFilter, cmd = s.pickerFilter.Update(km)
	if s.pickerFilter.Value() != before {
		pk.cursor = 0
		s.filterPicker()
	}
	return cmd
}

// refFormLines is the form (title, inputs, hint) and the lines that must
// stay visible (progress or the open question).
func (s *profilesScreen) refFormLines(w int) (form, urgent []string) {
	st := s.env.styles
	for _, in := range s.refInputs() {
		in.Width = max(w-lipgloss.Width(in.Prompt)-1, 1)
	}
	form = []string{
		st.PaneTitle.Render(fmt.Sprintf("Secret reference in %q", s.ref.profile)) + st.Dim.Render("  (envmgr only reads; create secrets with gopass)"),
		s.refVar.View(), s.refPath.View(), s.refField.View(),
	}
	if s.refField.Value() == "password" {
		form = append(form, st.Dim.Render(`leave the field empty to read the password (first line); "password" means a field with that name`))
	}
	switch s.mode {
	case modeRefChecking:
		urgent = []string{st.Dim.Render("checking the path in gopass (never decrypts); esc back")}
	case modeRefConfirmUnlisted, modeRefConfirmReplace:
		for _, q := range s.ref.question {
			for _, l := range wrapLines(q, w) {
				urgent = append(urgent, st.Error.Render(l))
			}
		}
	}
	return form, urgent
}

// pickerView draws the path picker over the whole body.
func (s *profilesScreen) pickerView(w, h int) string {
	st := s.env.styles
	pk := &s.ref.picker
	s.pickerFilter.Width = max(w-lipgloss.Width(s.pickerFilter.Prompt)-1, 1)
	title := "Pick a gopass path"
	if !pk.loading && pk.problem == "" {
		title += fmt.Sprintf(" (%d of %d)", len(pk.shown), len(pk.all))
	}
	lines := []string{
		fit(st.PaneTitle.Render(title)+st.Dim.Render("  names only; nothing is decrypted"), w),
		fit(s.pickerFilter.View(), w),
	}
	switch {
	case pk.loading:
		lines = append(lines, st.Dim.Render(fit("loading the names from gopass; esc back", w)))
	case pk.problem != "":
		for _, l := range wrapLines(pk.problem, w) {
			lines = append(lines, st.Error.Render(l))
		}
		lines = append(lines, st.Dim.Render(fit("esc returns to the form; you can type the path there", w)))
	case len(pk.shown) == 0:
		lines = append(lines, st.Dim.Render(fit("no match", w)))
	default:
		rows := h - len(lines)
		start, end := window(len(pk.shown), pk.cursor, rows)
		for i := start; i < end; i++ {
			mark := "  "
			if i == pk.cursor {
				mark = "> "
			}
			text := fit(mark+printable(pk.shown[i]), w)
			if i == pk.cursor {
				text = st.Selected.Render(text)
			}
			lines = append(lines, text)
		}
	}
	return block(lines, w, h)
}
