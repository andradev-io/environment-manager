package remote

import (
	"errors"
	"fmt"
	"reflect"

	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/hostsapply"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// protectedGroupError refuses a parent's hosts edit that would replace,
// remove or change the managed group of a profile with secret references (or
// one that cannot be read, so it might have them).
type protectedGroupError struct {
	profile    string
	unreadable bool
}

// protectedGroup is a protected group as it was before the edit.
type protectedGroup struct {
	group  hosts.Group
	reason *protectedGroupError
}

func (e *protectedGroupError) Error() string { return e.result().Error }

func (e *protectedGroupError) result() Result {
	why := "has secret references"
	if e.unreadable {
		why = "cannot be read on this child, so it might have secret references"
	}
	return Result{Code: CodeSecretProfile, Error: fmt.Sprintf(
		"the hosts entries of profile %q (group %q) are applied on this child and that profile %s; a parent may not replace, remove or change them (manage them on the child)",
		e.profile, hosts.ProfileGroup(e.profile), why)}
}

// hostsGuard watches one parent hosts edit. It runs under the profile store
// lock (taken before the hosts-file lock: always that order), so a reference
// added locally cannot appear between the check and the write.
type hostsGuard struct {
	l profile.Locked
	// applied is the profile recorded in hosts-applied.json. Edits that
	// rewrite that record (apply-profile, unapply) are refused when it is
	// protected, even if its group is not in the file.
	applied     string
	keepApplied bool
	protected   map[string]protectedGroup // by group name
	before      []byte                    // the file before the edit, protected entries hidden
	after       []byte                    // the same after the edit
}

// newHostsGuard reads the applied state of home. An unreadable state file
// leaves only the group names to go by: they are what an edit can touch.
func newHostsGuard(l profile.Locked, home string, keepApplied bool) *hostsGuard {
	st, _ := hostsapply.ReadState(home)
	return &hostsGuard{l: l, applied: st.Profile, keepApplied: keepApplied}
}

// protection reports whether a parent must keep its hands off profile name.
func protection(l profile.Locked, name string) *protectedGroupError {
	p, err := l.Get(name)
	if errors.Is(err, profile.ErrNotFound) {
		return nil
	}
	if err != nil {
		return &protectedGroupError{profile: name, unreadable: true}
	}
	if p.HasSecrets() {
		return &protectedGroupError{profile: name}
	}
	return nil
}

// wrap is a hostsapply.Guard: it records the protected groups, runs edit and
// refuses the result if any of them changed.
func (g *hostsGuard) wrap(d *hosts.Doc, edit func(*hosts.Doc) (bool, error)) (bool, error) {
	if err := g.collect(d); err != nil {
		return false, err
	}
	g.before = g.render(d)
	changed, err := edit(d)
	if err != nil {
		return false, err
	}
	if err := g.check(d); err != nil {
		return false, err
	}
	g.after = g.render(d)
	return changed, nil
}

func (g *hostsGuard) appliedProtection() *protectedGroupError {
	if !g.keepApplied || g.applied == "" {
		return nil
	}
	return protection(g.l, g.applied)
}

func (g *hostsGuard) collect(d *hosts.Doc) error {
	if pe := g.appliedProtection(); pe != nil {
		return pe
	}
	g.protected = map[string]protectedGroup{}
	for _, grp := range d.Groups {
		name, ok := hosts.ProfileOfGroup(grp.Name)
		if !ok {
			continue
		}
		if pe := protection(g.l, name); pe != nil {
			g.protected[grp.Name] = protectedGroup{group: copyGroup(grp), reason: pe}
		}
	}
	return nil
}

func (g *hostsGuard) check(d *hosts.Doc) error {
	for groupName, was := range g.protected {
		now := d.Group(groupName)
		if now == nil || !sameGroup(was.group, *now) {
			return was.reason
		}
	}
	return nil
}

// render is the file with the protected groups' entries left out (their
// header line stays: it shows only the profile name, which list shows too).
func (g *hostsGuard) render(d *hosts.Doc) []byte {
	if len(g.protected) == 0 {
		return nil
	}
	saved := d.Groups
	shown := make([]hosts.Group, 0, len(saved))
	for _, grp := range saved {
		if _, ok := g.protected[grp.Name]; ok {
			grp.Entries = nil
		}
		shown = append(shown, grp)
	}
	d.Groups = shown
	out := d.Render()
	d.Groups = saved
	return out
}

// finish turns the outcome of the update into the answer: a refusal, or the
// change with a diff that never shows protected entries.
func (g *hostsGuard) finish(ch hosts.Change, err error) (hosts.Change, *Result) {
	var pe *protectedGroupError
	if errors.As(err, &pe) {
		r := pe.result()
		return hosts.Change{}, &r
	}
	if err != nil {
		r := hostsFail(err)
		return hosts.Change{}, &r
	}
	if len(g.protected) == 0 || !ch.Changed {
		return ch, nil
	}
	ch.Diff = hosts.Diff(ch.Path, g.before, g.after)
	return ch, nil
}

func copyGroup(g hosts.Group) hosts.Group {
	out := hosts.Group{Name: g.Name, Enabled: g.Enabled, Entries: make([]hosts.Entry, 0, len(g.Entries))}
	for _, e := range g.Entries {
		out.Entries = append(out.Entries, hosts.Entry{IP: e.IP, Hostnames: append([]string(nil), e.Hostnames...)})
	}
	return out
}

func sameGroup(a, b hosts.Group) bool {
	return a.Enabled == b.Enabled && reflect.DeepEqual(copyGroup(a).Entries, copyGroup(b).Entries)
}

// guardedHostsEdit runs edit on the child's hosts file under the store lock
// with the guard. Without a store there are no profiles to protect.
func guardedHostsEdit(t Target, keepApplied bool, edit func(hostsapply.Guard) (hosts.Change, error)) (hosts.Change, *Result) {
	if t.Store == nil {
		ch, err := edit(nil)
		if err != nil {
			r := hostsFail(err)
			return ch, &r
		}
		return ch, nil
	}
	var ch hosts.Change
	var refusal *Result
	err := t.Store.WithLock(func(l profile.Locked) error {
		g := newHostsGuard(l, t.Store.Dir, keepApplied)
		ch, refusal = g.finish(edit(g.wrap))
		return nil
	})
	if err != nil {
		return hosts.Change{}, &Result{Error: err.Error()}
	}
	return ch, refusal
}
