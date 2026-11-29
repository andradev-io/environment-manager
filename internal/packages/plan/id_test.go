package plan

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/manager"
)

func sampleAction() Action {
	return Action{Kind: ActionCommand, Command: &manager.Command{
		Path: "/usr/bin/apt-get", Args: []string{"install", "--", "x"},
		Env: []string{"A=1"}, Elevate: true, Notes: []string{"n"},
	}}
}

func cloneAction(a Action) Action {
	c := *a.Command
	c.Args = append([]string(nil), c.Args...)
	c.Env = append([]string(nil), c.Env...)
	c.Notes = append([]string(nil), c.Notes...)
	return Action{Kind: a.Kind, Command: &c}
}

// mutate changes one field value in place, whatever its type, and reports
// false for a type it does not know (so a new kind of field fails the test
// instead of being skipped).
func mutate(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.String:
		v.SetString(v.String() + "x")
	case reflect.Bool:
		v.SetBool(!v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(v.Int() + 1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(v.Uint() + 1)
	case reflect.Slice:
		if v.Type().Elem().Kind() != reflect.String {
			return false
		}
		v.Set(reflect.Append(v, reflect.ValueOf("x")))
	default:
		return false
	}
	return true
}

// TestCanonicalCoversEveryField walks Action and its payload by reflection:
// changing any single field changes Canonical (or makes it an error), so a
// field added later that Canonical leaves out fails here.
func TestCanonicalCoversEveryField(t *testing.T) {
	base, err := sampleAction().Canonical()
	if err != nil {
		t.Fatal(err)
	}
	at := reflect.TypeOf(Action{})
	for i := 0; i < at.NumField(); i++ {
		f := at.Field(i)
		a := cloneAction(sampleAction())
		v := reflect.ValueOf(&a).Elem().Field(i)
		switch {
		case f.Type == reflect.TypeOf(&manager.Command{}):
			ct := f.Type.Elem()
			for j := 0; j < ct.NumField(); j++ {
				a := cloneAction(sampleAction())
				cv := reflect.ValueOf(a.Command).Elem().Field(j)
				if !mutate(cv) {
					t.Fatalf("manager.Command.%s has type %s, which this test cannot change: extend mutate and Canonical", ct.Field(j).Name, ct.Field(j).Type)
				}
				got, err := a.Canonical()
				if err != nil {
					t.Fatalf("Command.%s: %v", ct.Field(j).Name, err)
				}
				if bytes.Equal(got, base) {
					t.Errorf("changing Command.%s does not change Canonical", ct.Field(j).Name)
				}
			}
		case mutate(v):
			got, err := a.Canonical()
			if err == nil && bytes.Equal(got, base) {
				t.Errorf("changing Action.%s does not change Canonical", f.Name)
			}
		default:
			t.Fatalf("Action.%s has type %s, which this test cannot change: extend the test and Canonical", f.Name, f.Type)
		}
	}
}

func TestCanonicalUnambiguous(t *testing.T) {
	a := sampleAction()
	b := cloneAction(a)
	b.Command.Args = []string{"install", "--x"} // same bytes joined, other split
	a.Command.Args = []string{"install", "--", "x"}
	ca, _ := a.Canonical()
	b.Command.Args = []string{"install--", "x"}
	cb, _ := b.Canonical()
	if bytes.Equal(ca, cb) {
		t.Error("argument boundaries are not encoded")
	}
	// Moving a value from args to env changes it.
	c := cloneAction(a)
	c.Command.Args = append(c.Command.Args, "A=1")
	c.Command.Env = nil
	cc, _ := c.Canonical()
	if bytes.Equal(ca, cc) {
		t.Error("args and env are not separated")
	}
	// Argument order matters.
	d := cloneAction(a)
	d.Command.Args = []string{"x", "--", "install"}
	cd, _ := d.Canonical()
	if bytes.Equal(ca, cd) {
		t.Error("argument order is not encoded")
	}
}

func TestCanonicalUnknownKind(t *testing.T) {
	for _, a := range []Action{
		{Kind: "release", Command: sampleAction().Command},
		{Kind: "", Command: sampleAction().Command},
		{Kind: ActionCommand},
	} {
		if _, err := a.Canonical(); err == nil {
			t.Errorf("%+v: no error", a)
		}
		p := Plan{Entries: []Entry{{Name: "x", Status: Install, Action: &a}}}
		if id := p.ID(); id != "" {
			t.Errorf("%+v: id %q, want empty", a, id)
		}
		var buf bytes.Buffer
		if err := RenderText(&buf, p); err == nil || buf.Len() != 0 {
			t.Errorf("%+v: RenderText wrote %q, err %v", a, buf.String(), err)
		}
		if err := RenderJSON(&buf, p); err == nil || buf.Len() != 0 {
			t.Errorf("%+v: RenderJSON wrote %q, err %v", a, buf.String(), err)
		}
	}
}

// TestPlanID: any change of any action, of an entry name, or of the order
// changes the id; entries without an action do not count.
func TestPlanID(t *testing.T) {
	mk := func() Plan {
		a1, a2 := sampleAction(), cloneAction(sampleAction())
		a2.Command.Args = []string{"install", "--", "y"}
		return Plan{Entries: []Entry{
			{Name: "a", Status: Install, Action: &a1},
			{Name: "skip", Status: Skipped, Reason: "r"},
			{Name: "b", Status: Install, Action: &a2},
		}}
	}
	base := mk().ID()
	if len(base) != 64 {
		t.Fatalf("id %q", base)
	}
	if mk().ID() != base {
		t.Fatal("id is not stable")
	}
	changes := map[string]func(*Plan){
		"order":       func(p *Plan) { p.Entries[0], p.Entries[2] = p.Entries[2], p.Entries[0] },
		"name":        func(p *Plan) { p.Entries[0].Name = "c" },
		"path":        func(p *Plan) { p.Entries[2].Action.Command.Path = "/usr/bin/dnf" },
		"arg":         func(p *Plan) { p.Entries[2].Action.Command.Args[2] = "z" },
		"env":         func(p *Plan) { p.Entries[0].Action.Command.Env = nil },
		"elevate":     func(p *Plan) { p.Entries[0].Action.Command.Elevate = false },
		"notes":       func(p *Plan) { p.Entries[0].Action.Command.Notes = nil },
		"drop action": func(p *Plan) { p.Entries = p.Entries[:2] },
	}
	for name, ch := range changes {
		p := mk()
		ch(&p)
		if p.ID() == base {
			t.Errorf("%s: id unchanged", name)
		}
	}
	same := map[string]func(*Plan){
		"reason of a skipped entry": func(p *Plan) { p.Entries[1].Reason = "other" },
		"machine":                   func(p *Plan) { p.Machine.OS = "linux" },
	}
	for name, ch := range same {
		p := mk()
		ch(&p)
		if p.ID() != base {
			t.Errorf("%s: id changed", name)
		}
	}
}
