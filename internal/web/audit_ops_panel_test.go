package web

import (
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The panel's audit fixtures may use only the ops listed in HUB_AUDIT_OPS
// (panel/src/test-utils/hubAuditOps.ts), a hand-kept copy of the ops this
// package writes to the audit log; the "Audit log" section of
// .claude/docs/admin-panel.md lists them too. The test below collects the
// ops from the handlers' source and holds both lists to exactly that set.

const (
	panelAuditOpsPath = "../../panel/src/test-utils/hubAuditOps.ts"
	docAdminPanelPath = "../../.claude/docs/admin-panel.md"
)

// TestPanelAuditOpsMatchTheHub: HUB_AUDIT_OPS and the docs' Ops list name
// every audit op the handlers can write, and nothing else. It fails as well
// when an op of the handlers cannot be followed to a string literal, so a
// new op cannot slip past it.
func TestPanelAuditOpsMatchTheHub(t *testing.T) {
	hub, problems := collectAuditOps(".")
	for _, p := range problems {
		t.Error(p)
	}
	if len(hub) == 0 {
		t.Fatal("no audit op found in the handlers")
	}
	t.Logf("the handlers write %d audit ops: %q", len(hub), sortedAuditOps(hub))
	for _, list := range []struct {
		what, path string
		parse      func(string) ([]string, error)
	}{
		{"HUB_AUDIT_OPS in panel/src/test-utils/hubAuditOps.ts", panelAuditOpsPath, panelAuditOps},
		{`the Ops list of the "Audit log" section of .claude/docs/admin-panel.md`, docAdminPanelPath, docAuditOps},
	} {
		b, err := os.ReadFile(list.path)
		if err != nil {
			t.Errorf("%s: %v", list.what, err)
			continue
		}
		ops, err := list.parse(string(b))
		if err != nil {
			t.Errorf("%s: %v", list.what, err)
			continue
		}
		if diff := auditOpsDiff(withoutPendingOps(t, list.what, hub, ops), ops); diff != "" {
			t.Errorf("%s does not match the audit ops the handlers write:\n%s", list.what, diff)
		}
	}
}

// pendingAuditOps are ops the handlers write before the panel's list and the
// docs catch up: phase F's package request ops (work package F-5), which the
// panel's fixtures (panel/src/test-utils/hubAuditOps.ts) and the docs' Ops
// list gain in the integration step. Each may be missing from a list; once a
// list names it the test holds the list to it like any other op. Drop an op
// from here as soon as both lists have it.
var pendingAuditOps = map[string]bool{
	"packages.request": true,
	"packages.send":    true,
	"packages.cancel":  true,
}

// withoutPendingOps returns hub without the pending ops that listed does not
// name yet.
func withoutPendingOps(t *testing.T, what string, hub auditOpSites, listed []string) auditOpSites {
	t.Helper()
	named := map[string]bool{}
	for _, op := range listed {
		named[op] = true
	}
	out := auditOpSites{}
	for op, at := range hub {
		if pendingAuditOps[op] && !named[op] {
			t.Logf("%s does not name %q yet (pending)", what, op)
			continue
		}
		out[op] = at
	}
	return out
}

// TestAuditOpsCheckerCatchesDrift proves the checker: it follows ops through
// parameters, local variables and the Op field's address, ignores other
// types' Op fields, reports every op it cannot follow, and finds a renamed op
// in the handlers and an op missing from the panel's list or the docs.
func TestAuditOpsCheckerCatchesDrift(t *testing.T) {
	t.Run("collector", func(t *testing.T) {
		dir := t.TempDir()
		src := `package fake

import "example.com/remote"

type auditEntry struct{ Op, Profile string }

type job struct{ Op string }

const constOp = "fake.const"

func record(e *auditEntry) {}

func literal() { record(&auditEntry{Op: "fake.literal"}) }

func viaParam(op string) { record(&auditEntry{Op: op}) }

func callers() { viaParam("fake.param"); viaParam(constOp) }

func viaLocal(on bool) {
	op := "fake.local.off"
	if on {
		op = "fake.local.on"
	}
	e := auditEntry{Profile: "p"}
	e.Op = op
	record(&e)
}

func clean(s string) string { return s }

func bound(e auditEntry) auditEntry {
	e.Op = clean(e.Op)
	return e
}

func ignored() {
	_ = job{Op: "not.an.audit.op"}
	_ = remote.Job{Op: "not.either"}
}

func computed(name string) { record(&auditEntry{Op: "fake." + name}) }

func fromField(j job) { record(&auditEntry{Op: j.Op}) }

func positional() { record(&auditEntry{"fake.positional", "p"}) }

var asValue = viaValue

func viaValue(op string) { record(&auditEntry{Op: op}) }
`
		if err := os.WriteFile(filepath.Join(dir, "fake.go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		ops, problems := collectAuditOps(dir)
		want := []string{"fake.const", "fake.literal", "fake.local.off", "fake.local.on", "fake.param"}
		if got := sortedAuditOps(ops); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("collected %q, want %q", got, want)
		}
		for _, needle := range []string{`"fake." + name`, "j.Op", "without field names", "viaValue is used other than in a call"} {
			found := false
			for _, p := range problems {
				found = found || strings.Contains(p, needle)
			}
			if !found {
				t.Errorf("no problem reported for %s: %q", needle, problems)
			}
		}
		if len(problems) != 4 {
			t.Errorf("%d problems, want 4: %q", len(problems), problems)
		}
	})

	// C10 L4: an op written through the address of the Op field is followed
	// when it can be (*(&e.Op) = op, or a local p := &e.Op then *p = op), and
	// reported when it cannot (the address passed on, a pointer copied), as
	// are an op set by a range loop and an entry converted from another type.
	// The collector used to miss all of them without a word.
	t.Run("ops written through an address or a conversion", func(t *testing.T) {
		dir := t.TempDir()
		src := `package fake

import "fmt"

type auditEntry struct{ Op, Profile string }

type lookalike struct{ Op, Profile string }

func record(e *auditEntry) {}

func setOp(p *string, op string) { *p = op }

func run(ops []string) {
	e := auditEntry{Profile: "p"}
	*(&e.Op) = "fake.star"
	p := &e.Op
	*p = "fake.pointer"
	if *p != "" {
		record(&e)
	}
	setOp(&e.Op, "fake.passed")
	fmt.Sscan("fake.scanned", &e.Op)
	q := &e.Op
	setOp(q, "fake.copied")
	for _, e.Op = range ops {
		record(&e)
	}
	record((*auditEntry)(&lookalike{Op: "fake.converted"}))
	f := auditEntry(lookalike{Op: "fake.converted.value"})
	record(&f)
	g := auditEntry(e)
	record(&g)
	record((*auditEntry)(nil))
}
`
		if err := os.WriteFile(filepath.Join(dir, "fake.go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		ops, problems := collectAuditOps(dir)
		want := []string{"fake.pointer", "fake.star"}
		if got := sortedAuditOps(ops); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("collected %q, want %q", got, want)
		}
		lineOf := func(code string) string {
			t.Helper()
			for i, l := range strings.Split(src, "\n") {
				if strings.Contains(l, code) {
					return fmt.Sprintf("fake.go:%d: ", i+1)
				}
			}
			t.Fatalf("no line of the source holds %q", code)
			return ""
		}
		wantProblems := []string{
			lineOf(`setOp(&e.Op, "fake.passed")`) + "the address of an audit entry's Op field",
			lineOf(`fmt.Sscan(`) + "the address of an audit entry's Op field",
			lineOf(`setOp(q, "fake.copied")`) + "the op pointer q",
			lineOf(`for _, e.Op = range ops`) + "an op set by a range loop",
			lineOf(`(*auditEntry)(&lookalike`) + "a conversion to (*auditEntry)",
			lineOf(`auditEntry(lookalike{`) + "a conversion to auditEntry",
		}
		for _, w := range wantProblems {
			found := false
			for _, p := range problems {
				found = found || strings.HasPrefix(p, w)
			}
			if !found {
				t.Errorf("no problem reported as %q: %q", w, problems)
			}
		}
		if len(problems) != len(wantProblems) {
			t.Errorf("%d problems, want %d: %q", len(problems), len(wantProblems), problems)
		}
	})

	hub, problems := collectAuditOps(".")
	if len(problems) > 0 || len(hub) == 0 {
		t.Fatalf("collecting the handlers' ops: %d ops, problems %q", len(hub), problems)
	}
	ts, err := os.ReadFile(panelAuditOpsPath)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("an op renamed in the handlers", func(t *testing.T) {
		dir := t.TempDir()
		renamed := false
		entries, err := os.ReadDir(".")
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			src := string(b)
			if strings.Contains(src, `"tokens.revoke"`) {
				src = strings.Replace(src, `"tokens.revoke"`, `"tokens.revoked"`, 1)
				renamed = true
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if !renamed {
			t.Fatal(`no handler source holds "tokens.revoke"`)
		}
		copied, problems := collectAuditOps(dir)
		if len(problems) > 0 {
			t.Fatalf("problems in the copy: %q", problems)
		}
		listed, err := panelAuditOps(string(ts))
		if err != nil {
			t.Fatal(err)
		}
		diff := auditOpsDiff(copied, listed)
		if !strings.Contains(diff, `"tokens.revoked"`) || !strings.Contains(diff, `"tokens.revoke" is listed`) {
			t.Fatalf("the renamed op was not reported:\n%s", diff)
		}
	})

	t.Run("an op missing from HUB_AUDIT_OPS", func(t *testing.T) {
		text := strings.Replace(string(ts), "'webhooks.delivery.resend',", "", 1)
		listed, err := panelAuditOps(text)
		if err != nil {
			t.Fatal(err)
		}
		if diff := auditOpsDiff(hub, listed); !strings.Contains(diff, `missing "webhooks.delivery.resend"`) {
			t.Fatalf("the missing op was not reported:\n%s", diff)
		}
		if _, err := panelAuditOps(strings.Replace(string(ts), "'tags.set',", "...OTHER_OPS,", 1)); err == nil {
			t.Fatal("an entry that is not a quoted string was accepted")
		}
	})

	t.Run("an op missing from the docs", func(t *testing.T) {
		md, err := os.ReadFile(docAdminPanelPath)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Replace(string(md), "`tokens.create|revoke`", "`tokens.create`", 1)
		listed, err := docAuditOps(text)
		if err != nil {
			t.Fatal(err)
		}
		if diff := auditOpsDiff(hub, listed); !strings.Contains(diff, `missing "tokens.revoke"`) {
			t.Fatalf("the missing op was not reported:\n%s", diff)
		}
	})
}

// auditOpSites maps each audit op to the places (file:line) that write it.
type auditOpSites map[string][]string

func sortedAuditOps(ops auditOpSites) []string {
	out := make([]string, 0, len(ops))
	for op := range ops {
		out = append(out, op)
	}
	sort.Strings(out)
	return out
}

// auditOpAt is one op and where its string literal is.
type auditOpAt struct {
	op, at string
}

// auditOpParam is a function parameter: index in fn's parameters. A nil fn
// is a parameter of a function literal, which cannot be followed.
type auditOpParam struct {
	fn    *types.Func
	index int
}

// auditOpCollector finds the audit ops the non-test Go files of one package
// can write: the Op field of every auditEntry composite literal and every
// assignment to an auditEntry's Op field, also through the field's address
// (*(&e.Op) = op, or a local p := &e.Op and then *p = op), each followed back
// to string literals (or string constants) through function parameters (to
// every call site) and local variables (to every assignment). Anything else
// is reported as a problem, among them the field's address passed on or
// stored, an op set by a range loop and an entry converted from another
// type. The files are type-checked on their own: imported packages are left
// empty, which keeps this package's own types (the entry and the functions
// that build one) and leaves every other type unresolved, so an Op field of
// another type (remote.Job) is never taken for an audit op. An entry filled
// by reflection (json.Unmarshal into it) is out of its sight; the package
// does that only to read entries back for paging.
type auditOpCollector struct {
	fset      *token.FileSet
	files     []*ast.File
	info      *types.Info
	pkg       *types.Package
	entry     types.Type
	opField   *types.Var
	parents   map[ast.Node]ast.Node
	params    map[*types.Var]auditOpParam
	following map[*types.Var]bool
	pointers  map[*types.Var]bool // local variables that hold an Op field's address
	ops       auditOpSites
	problems  []string
}

// auditOpsImporter hands the type checker an empty package for every import.
type auditOpsImporter struct{}

func (auditOpsImporter) Import(path string) (*types.Package, error) {
	pkg := types.NewPackage(path, path[strings.LastIndex(path, "/")+1:])
	pkg.MarkComplete()
	return pkg, nil
}

// collectAuditOps returns the audit ops of the package in dir and the
// problems found on the way (each a file:line and what could not be
// followed).
func collectAuditOps(dir string) (auditOpSites, []string) {
	c := &auditOpCollector{
		fset:      token.NewFileSet(),
		parents:   map[ast.Node]ast.Node{},
		params:    map[*types.Var]auditOpParam{},
		following: map[*types.Var]bool{},
		pointers:  map[*types.Var]bool{},
		ops:       auditOpSites{},
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, []string{err.Error()}
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(c.fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, []string{err.Error()}
		}
		c.files = append(c.files, f)
	}
	c.info = &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	conf := types.Config{Importer: auditOpsImporter{}, Error: func(error) {}}
	c.pkg, _ = conf.Check("auditops", c.fset, c.files, c.info)
	if !c.findOpField() {
		return nil, c.problems
	}
	c.index()
	for _, f := range c.files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CompositeLit:
				if c.isEntry(c.info.TypeOf(n)) {
					c.literal(n)
				}
			case *ast.AssignStmt:
				c.assign(n)
			case *ast.UnaryExpr:
				c.address(n)
			case *ast.RangeStmt:
				c.rangeOp(n)
			case *ast.CallExpr:
				c.conversion(n)
			}
			return true
		})
	}
	sort.Strings(c.problems)
	return c.ops, c.problems
}

// findOpField looks up the auditEntry type and its Op field.
func (c *auditOpCollector) findOpField() bool {
	obj, _ := c.pkg.Scope().Lookup("auditEntry").(*types.TypeName)
	if obj == nil {
		c.problems = append(c.problems, "no auditEntry type in the package")
		return false
	}
	c.entry = obj.Type()
	if st, ok := c.entry.Underlying().(*types.Struct); ok {
		for i := range st.NumFields() {
			if st.Field(i).Name() == "Op" {
				c.opField = st.Field(i)
			}
		}
	}
	if c.opField == nil {
		c.problems = append(c.problems, "auditEntry has no Op field")
		return false
	}
	return true
}

// index records the parent of every node and the parameters of every
// function.
func (c *auditOpCollector) index() {
	for _, f := range c.files {
		var stack []ast.Node
		ast.Inspect(f, func(n ast.Node) bool {
			if n == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			if len(stack) > 0 {
				c.parents[n] = stack[len(stack)-1]
			}
			stack = append(stack, n)
			switch n := n.(type) {
			case *ast.FuncDecl:
				fn, _ := c.info.Defs[n.Name].(*types.Func)
				c.addParams(n.Type, fn)
			case *ast.FuncLit:
				c.addParams(n.Type, nil)
			}
			return true
		})
	}
}

func (c *auditOpCollector) addParams(ft *ast.FuncType, fn *types.Func) {
	i := 0
	for _, field := range ft.Params.List {
		if len(field.Names) == 0 {
			i++
			continue
		}
		for _, name := range field.Names {
			if v, ok := c.info.Defs[name].(*types.Var); ok {
				c.params[v] = auditOpParam{fn: fn, index: i}
			}
			i++
		}
	}
}

func (c *auditOpCollector) isEntry(t types.Type) bool {
	if t == nil {
		return false
	}
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	return types.Identical(t, c.entry)
}

func (c *auditOpCollector) problem(n ast.Node, format string, args ...any) {
	c.problems = append(c.problems, c.pos(n)+": "+fmt.Sprintf(format, args...))
}

func (c *auditOpCollector) pos(n ast.Node) string {
	p := c.fset.Position(n.Pos())
	return fmt.Sprintf("%s:%d", filepath.Base(p.Filename), p.Line)
}

func (c *auditOpCollector) add(e ast.Expr) {
	for _, o := range c.resolve(e) {
		c.ops[o.op] = append(c.ops[o.op], o.at)
	}
}

// literal collects the Op of an auditEntry composite literal.
func (c *auditOpCollector) literal(lit *ast.CompositeLit) {
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			c.problem(lit, "an auditEntry literal without field names; name its fields so its op can be found")
			return
		}
		if id, ok := kv.Key.(*ast.Ident); ok && id.Name == "Op" {
			c.add(kv.Value)
		}
	}
}

// assign collects the ops assigned to an auditEntry's Op field. Setting the
// op to a function of this package applied to the entry's own op (as
// hdlBoundEntry cleans every field) adds no op.
func (c *auditOpCollector) assign(as *ast.AssignStmt) {
	for i, lhs := range as.Lhs {
		sel, ok := ast.Unparen(lhs).(*ast.SelectorExpr)
		if !ok || !c.isOpField(sel) {
			continue
		}
		if as.Tok != token.ASSIGN || len(as.Rhs) != len(as.Lhs) {
			c.problem(as, "an op set with %s; set it with = and one value", as.Tok)
			continue
		}
		if c.rewritesItself(sel, as.Rhs[i]) {
			continue
		}
		c.add(as.Rhs[i])
	}
}

func (c *auditOpCollector) isOpField(sel *ast.SelectorExpr) bool {
	s := c.info.Selections[sel]
	return s != nil && s.Obj() == c.opField
}

// rewritesItself reports whether rhs is f(x.Op) for the x of sel (x.Op) and
// a function f of this package.
func (c *auditOpCollector) rewritesItself(sel *ast.SelectorExpr, rhs ast.Expr) bool {
	call, ok := ast.Unparen(rhs).(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}
	fn, ok := ast.Unparen(call.Fun).(*ast.Ident)
	if !ok {
		return false
	}
	if f, ok := c.info.Uses[fn].(*types.Func); !ok || f.Pkg() != c.pkg {
		return false
	}
	arg, ok := ast.Unparen(call.Args[0]).(*ast.SelectorExpr)
	if !ok || !c.isOpField(arg) {
		return false
	}
	x, ok1 := ast.Unparen(sel.X).(*ast.Ident)
	y, ok2 := ast.Unparen(arg.X).(*ast.Ident)
	return ok1 && ok2 && c.info.Uses[x] != nil && c.info.Uses[x] == c.info.Uses[y]
}

// outer returns the outermost expression that is n in parentheses (n itself
// when n has none) and that expression's parent.
func (c *auditOpCollector) outer(n ast.Node) (ast.Node, ast.Node) {
	for {
		p := c.parents[n]
		pe, ok := p.(*ast.ParenExpr)
		if !ok {
			return n, p
		}
		n = pe
	}
}

// isOpAddress reports whether e is the address of an auditEntry's Op field
// (&x.Op).
func (c *auditOpCollector) isOpAddress(e ast.Expr) bool {
	u, ok := ast.Unparen(e).(*ast.UnaryExpr)
	if !ok || u.Op != token.AND {
		return false
	}
	sel, ok := ast.Unparen(u.X).(*ast.SelectorExpr)
	return ok && c.isOpField(sel)
}

// address follows an op written through the address of an auditEntry's Op
// field: *(&e.Op) = op, or a local variable p := &e.Op (or var p = &e.Op)
// and then *p = op. Any other use of the address (passed to a function,
// stored, returned) is reported: what is written through it cannot be
// followed.
func (c *auditOpCollector) address(u *ast.UnaryExpr) {
	if !c.isOpAddress(u) {
		return
	}
	n, parent := c.outer(u)
	switch p := parent.(type) {
	case *ast.StarExpr:
		c.throughPointer(p)
		return
	case *ast.AssignStmt:
		if (p.Tok == token.DEFINE || p.Tok == token.ASSIGN) && len(p.Lhs) == len(p.Rhs) {
			for i, rhs := range p.Rhs {
				if rhs != n {
					continue
				}
				if v := c.localVar(p.Lhs[i]); v != nil {
					c.pointer(v)
					return
				}
			}
		}
	case *ast.ValueSpec:
		if len(p.Names) == len(p.Values) {
			for i, value := range p.Values {
				if value != n {
					continue
				}
				if v := c.localVar(p.Names[i]); v != nil {
					c.pointer(v)
					return
				}
			}
		}
	}
	c.problem(u, "the address of an audit entry's Op field is taken here, so the op written through it cannot be followed; set the field directly")
}

// localVar returns the local variable e names, or nil.
func (c *auditOpCollector) localVar(e ast.Expr) *types.Var {
	id, ok := ast.Unparen(e).(*ast.Ident)
	if !ok {
		return nil
	}
	obj := c.info.Defs[id]
	if obj == nil {
		obj = c.info.Uses[id]
	}
	v, ok := obj.(*types.Var)
	if !ok || v.Parent() == nil || v.Parent() == c.pkg.Scope() {
		return nil
	}
	return v
}

// pointer follows the local variable v, which holds the address of an Op
// field: *v = op adds op and a read of *v adds nothing; v set to such an
// address again is followed there; any other use of v (passed on, copied,
// set to something else) is reported.
func (c *auditOpCollector) pointer(v *types.Var) {
	if c.pointers[v] {
		return
	}
	c.pointers[v] = true
	for id, obj := range c.info.Uses {
		if obj != v {
			continue
		}
		n, parent := c.outer(id)
		switch p := parent.(type) {
		case *ast.StarExpr:
			c.throughPointer(p)
			continue
		case *ast.AssignStmt:
			if c.setsOpAddress(p, n) {
				continue
			}
		}
		c.problem(id, "the op pointer %s is used other than as *%s, so what is written through it cannot be followed", v.Name(), v.Name())
	}
}

// setsOpAddress reports whether lhs is set to the address of an Op field by
// as.
func (c *auditOpCollector) setsOpAddress(as *ast.AssignStmt, lhs ast.Node) bool {
	if (as.Tok != token.DEFINE && as.Tok != token.ASSIGN) || len(as.Lhs) != len(as.Rhs) {
		return false
	}
	for i, l := range as.Lhs {
		if l == lhs {
			return c.isOpAddress(as.Rhs[i])
		}
	}
	return false
}

// throughPointer handles *x, where x is the address of an Op field. Set by
// an assignment, its value is an op (set with = and one value, like the
// field itself); taken by address again or set by a range loop, it is
// reported; read, it adds nothing.
func (c *auditOpCollector) throughPointer(star *ast.StarExpr) {
	n, parent := c.outer(star)
	switch p := parent.(type) {
	case *ast.AssignStmt:
		for i, lhs := range p.Lhs {
			if lhs != n {
				continue
			}
			if p.Tok != token.ASSIGN || len(p.Rhs) != len(p.Lhs) {
				c.problem(p, "an op set with %s; set it with = and one value", p.Tok)
				return
			}
			c.add(p.Rhs[i])
			return
		}
	case *ast.UnaryExpr:
		if p.Op == token.AND {
			c.problem(p, "the address of an audit entry's Op field is taken again, so the op written through it cannot be followed")
		}
	case *ast.RangeStmt:
		if p.Key == n || p.Value == n {
			c.problem(p, "an op set by a range loop cannot be followed")
		}
	}
}

// rangeOp reports an Op field set by a range loop (for _, e.Op = range
// ops): the op comes from the ranged value, which is not followed.
func (c *auditOpCollector) rangeOp(r *ast.RangeStmt) {
	for _, x := range []ast.Expr{r.Key, r.Value} {
		if sel, ok := ast.Unparen(x).(*ast.SelectorExpr); ok && c.isOpField(sel) {
			c.problem(r, "an op set by a range loop cannot be followed")
		}
	}
}

// conversion reports a conversion to auditEntry or *auditEntry from another
// type: the op then comes from a value of that type, which is not followed.
// A conversion from the entry's own type, or of nil, carries no new op.
func (c *auditOpCollector) conversion(call *ast.CallExpr) {
	tv, ok := c.info.Types[call.Fun]
	if !ok || !tv.IsType() || len(call.Args) != 1 || !c.isEntry(tv.Type) {
		return
	}
	arg := c.info.TypeOf(call.Args[0])
	if b, ok := arg.(*types.Basic); ok && b.Kind() == types.UntypedNil {
		return
	}
	if arg != nil && types.Identical(arg, tv.Type) {
		return
	}
	c.problem(call, "a conversion to %s from another type; build the entry as an auditEntry literal so its op can be found", types.ExprString(call.Fun))
}

// resolve follows e to the string literals it can hold.
func (c *auditOpCollector) resolve(e ast.Expr) []auditOpAt {
	e = ast.Unparen(e)
	if tv, ok := c.info.Types[e]; ok && tv.Value != nil && tv.Value.Kind() == constant.String {
		return []auditOpAt{{op: constant.StringVal(tv.Value), at: c.pos(e)}}
	}
	id, ok := e.(*ast.Ident)
	var v *types.Var
	if ok {
		v, _ = c.info.Uses[id].(*types.Var)
	}
	if v == nil {
		c.problem(e, "the op %s is not a string literal and cannot be followed to one", types.ExprString(e))
		return nil
	}
	if c.following[v] {
		return nil // a cycle; its other sources are followed already
	}
	c.following[v] = true
	defer delete(c.following, v)
	if p, ok := c.params[v]; ok {
		if p.fn == nil {
			c.problem(e, "the op %s is a parameter of a function literal and cannot be followed", v.Name())
			return nil
		}
		return c.fromCalls(p.fn, p.index)
	}
	if v.Parent() == c.pkg.Scope() {
		c.problem(e, "the op %s is a package-level variable and cannot be followed", v.Name())
		return nil
	}
	return c.fromAssignments(v, e)
}

// fromCalls follows parameter index of fn to the argument of every call.
func (c *auditOpCollector) fromCalls(fn *types.Func, index int) []auditOpAt {
	var out []auditOpAt
	sig, _ := fn.Type().(*types.Signature)
	for id, obj := range c.info.Uses {
		if obj != fn {
			continue
		}
		node := ast.Node(id)
		if sel, ok := c.parents[id].(*ast.SelectorExpr); ok && sel.Sel == id {
			if s := c.info.Selections[sel]; s != nil && s.Kind() != types.MethodVal {
				c.problem(id, "%s is used as a method expression, so its op argument cannot be followed", fn.Name())
				continue
			}
			node = sel
		}
		call, ok := c.parents[node].(*ast.CallExpr)
		if !ok || call.Fun != node {
			c.problem(id, "%s is used other than in a call, so its op argument cannot be followed", fn.Name())
			continue
		}
		if call.Ellipsis.IsValid() || index >= len(call.Args) || (sig != nil && sig.Variadic() && index >= sig.Params().Len()-1) {
			c.problem(call, "the op argument of this call of %s cannot be followed", fn.Name())
			continue
		}
		out = append(out, c.resolve(call.Args[index])...)
	}
	return out
}

// fromAssignments follows local variable v to every value it is given.
func (c *auditOpCollector) fromAssignments(v *types.Var, use ast.Expr) []auditOpAt {
	var out []auditOpAt
	found := false
	objOf := func(id *ast.Ident) types.Object {
		if o := c.info.Defs[id]; o != nil {
			return o
		}
		return c.info.Uses[id]
	}
	for _, f := range c.files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				for i, lhs := range n.Lhs {
					if id, ok := ast.Unparen(lhs).(*ast.Ident); !ok || objOf(id) != v {
						continue
					}
					found = true
					if (n.Tok != token.ASSIGN && n.Tok != token.DEFINE) || len(n.Rhs) != len(n.Lhs) {
						c.problem(n, "the op variable %s is set in a way that cannot be followed", v.Name())
						continue
					}
					out = append(out, c.resolve(n.Rhs[i])...)
				}
			case *ast.ValueSpec:
				for i, name := range n.Names {
					if c.info.Defs[name] != v {
						continue
					}
					found = true
					if len(n.Values) != len(n.Names) {
						c.problem(n, "the op variable %s is declared without its own value", v.Name())
						continue
					}
					out = append(out, c.resolve(n.Values[i])...)
				}
			case *ast.UnaryExpr:
				if id, ok := ast.Unparen(n.X).(*ast.Ident); ok && n.Op == token.AND && c.info.Uses[id] == v {
					c.problem(n, "the address of the op variable %s is taken, so it cannot be followed", v.Name())
				}
			case *ast.RangeStmt:
				for _, x := range []ast.Expr{n.Key, n.Value} {
					if id, ok := x.(*ast.Ident); ok && objOf(id) == v {
						c.problem(n, "the op variable %s is set by a range loop and cannot be followed", v.Name())
					}
				}
			}
			return true
		})
	}
	if !found {
		c.problem(use, "no value of the op variable %s was found", v.Name())
	}
	return out
}

// panelAuditOps returns the entries of the HUB_AUDIT_OPS array literal in
// the TypeScript source ts; every entry must be a plain quoted string.
func panelAuditOps(ts string) ([]string, error) {
	_, rest, ok := strings.Cut(ts, "export const HUB_AUDIT_OPS")
	if !ok {
		return nil, errors.New("no `export const HUB_AUDIT_OPS`")
	}
	_, rest, ok = strings.Cut(rest, "= [")
	if !ok {
		return nil, errors.New("HUB_AUDIT_OPS is not an array literal")
	}
	body, _, ok := strings.Cut(rest, "]")
	if !ok {
		return nil, errors.New("the HUB_AUDIT_OPS array does not end")
	}
	var out []string
	for _, line := range strings.Split(body, "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		for _, item := range strings.Split(line, ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			if len(item) < 2 || (item[0] != '\'' && item[0] != '"') || item[len(item)-1] != item[0] || strings.ContainsAny(item[1:len(item)-1], "'\"\\`") {
				return nil, fmt.Errorf("HUB_AUDIT_OPS entry %s is not a plain quoted string", item)
			}
			out = append(out, item[1:len(item)-1])
		}
	}
	if len(out) == 0 {
		return nil, errors.New("HUB_AUDIT_OPS is empty")
	}
	return out, nil
}

var (
	docOpsSentenceEnd = regexp.MustCompile(`\.(\s|$)`)
	docOpsItem        = regexp.MustCompile("`([^`]*)`")
	docOpsForm        = regexp.MustCompile(`^[a-z]+(\.[a-z-]+)+(\|[a-z-]+)*$`)
)

// docAuditOps returns the ops of the "Ops:" sentence in the "### Audit log"
// section of the admin panel doc. An item `a.b|c` stands for a.b and a.c:
// each alternative after the first replaces the first one's last part.
func docAuditOps(md string) ([]string, error) {
	md = strings.ReplaceAll(md, "\r\n", "\n")
	_, sec, ok := strings.Cut(md, "\n### Audit log\n")
	if !ok {
		return nil, errors.New(`no "### Audit log" section`)
	}
	if i := strings.Index(sec, "\n#"); i >= 0 {
		sec = sec[:i]
	}
	_, sentence, ok := strings.Cut(sec, " Ops: ")
	if !ok {
		return nil, errors.New(`no "Ops: " sentence in the "Audit log" section`)
	}
	if loc := docOpsSentenceEnd.FindStringIndex(sentence); loc != nil {
		sentence = sentence[:loc[0]]
	}
	var out []string
	for _, m := range docOpsItem.FindAllStringSubmatch(sentence, -1) {
		if !docOpsForm.MatchString(m[1]) {
			return nil, fmt.Errorf("the Ops item `%s` is not an op or a|b list of ops", m[1])
		}
		alts := strings.Split(m[1], "|")
		prefix := alts[0][:strings.LastIndex(alts[0], ".")+1]
		out = append(out, alts[0])
		for _, alt := range alts[1:] {
			out = append(out, prefix+alt)
		}
	}
	if len(out) == 0 {
		return nil, errors.New(`the "Ops: " sentence names no op`)
	}
	return out, nil
}

// auditOpsDiff describes how listed differs from the ops the handlers write:
// ops it misses (with where they are written), ops no handler writes, and
// ops listed more than once. It is empty when they match.
func auditOpsDiff(hub auditOpSites, listed []string) string {
	count := map[string]int{}
	for _, op := range listed {
		count[op]++
	}
	var lines []string
	for _, op := range sortedAuditOps(hub) {
		if count[op] == 0 {
			lines = append(lines, fmt.Sprintf("  missing %q (written at %s)", op, strings.Join(hub[op], ", ")))
		}
	}
	names := make([]string, 0, len(count))
	for op := range count {
		names = append(names, op)
	}
	sort.Strings(names)
	for _, op := range names {
		if _, ok := hub[op]; !ok {
			lines = append(lines, fmt.Sprintf("  %q is listed, but no handler writes it", op))
		}
		if count[op] > 1 {
			lines = append(lines, fmt.Sprintf("  %q is listed %d times", op, count[op]))
		}
	}
	return strings.Join(lines, "\n")
}
