package install

import (
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// Deep copies: a Prepared keeps its own copy of everything that decides what
// runs, and hands out copies, so nothing a caller does to what it received
// changes a step after ID was shown.

func cloneStrings(s []string) []string {
	if s == nil {
		return nil
	}
	return append(make([]string, 0, len(s)), s...)
}

func cloneCommand(c *manager.Command) *manager.Command {
	if c == nil {
		return nil
	}
	return &manager.Command{Path: c.Path, Args: cloneStrings(c.Args), Env: cloneStrings(c.Env), Elevate: c.Elevate, Notes: cloneStrings(c.Notes)}
}

func cloneAction(a plan.Action) plan.Action {
	return plan.Action{Kind: a.Kind, Command: cloneCommand(a.Command)}
}

func cloneWhen(w catalog.When) catalog.When {
	out := catalog.When{OS: cloneStrings(w.OS), Arch: cloneStrings(w.Arch), Distro: cloneStrings(w.Distro)}
	if w.MinVersion != nil {
		out.MinVersion = make(map[string]string, len(w.MinVersion))
		for k, v := range w.MinVersion {
			out.MinVersion[k] = v
		}
	}
	return out
}

func cloneEntry(e plan.Entry) plan.Entry {
	out := e
	if e.Action != nil {
		a := cloneAction(*e.Action)
		out.Action = &a
	}
	if e.Manual != nil {
		out.Manual = make([]catalog.Manual, len(e.Manual))
		for i, m := range e.Manual {
			out.Manual[i] = catalog.Manual{When: cloneWhen(m.When), Note: m.Note, URL: m.URL}
		}
	}
	return out
}

func cloneMachine(m platform.Machine) platform.Machine {
	out := m
	out.Distro.IDLike = cloneStrings(m.Distro.IDLike)
	if m.Shells != nil {
		out.Shells = append([]platform.Shell(nil), m.Shells...)
	}
	out.Warnings = cloneStrings(m.Warnings)
	return out
}

func cloneInfo(i platform.ManagerInfo) platform.ManagerInfo {
	out := i
	out.Buckets = cloneStrings(i.Buckets)
	return out
}

func clonePlan(p plan.Plan) plan.Plan {
	out := p
	out.Machine = cloneMachine(p.Machine)
	if p.Entries != nil {
		out.Entries = make([]plan.Entry, len(p.Entries))
		for i, e := range p.Entries {
			out.Entries[i] = cloneEntry(e)
		}
	}
	if p.Managers != nil {
		out.Managers = make([]platform.ManagerInfo, len(p.Managers))
		for i, m := range p.Managers {
			out.Managers[i] = cloneInfo(m)
		}
	}
	return out
}

func cloneStep(s Step) Step {
	out := s
	out.Entry = cloneEntry(s.Entry)
	out.Action = cloneAction(s.Action)
	out.Argv = cloneStrings(s.Argv)
	out.Env = cloneStrings(s.Env)
	out.Notes = cloneStrings(s.Notes)
	return out
}

func cloneItems(items []Item) []Item {
	if items == nil {
		return nil
	}
	return append(make([]Item, 0, len(items)), items...)
}
