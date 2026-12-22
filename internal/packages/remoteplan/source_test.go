package remoteplan

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

const module = "github.com/andradev-io/environment-manager"

// sourceFiles are the planner's own (non-test) Go files and their text.
func sourceFiles(t *testing.T) map[string]string {
	t.Helper()
	matches, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal("the package's files could not be listed")
	}
	out := map[string]string{}
	for _, f := range matches {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("%s could not be read", f)
		}
		out[f] = string(b)
	}
	if len(out) == 0 {
		t.Fatal("no source files")
	}
	return out
}

// Test group 1, source scan: the planner's code names nothing that runs or
// records anything (the engine's Run and RecordApproval, a runner's Attach or
// Query), no option a person chooses with a flag, and no process runner. The
// only engine options it builds are PlanOnly alone.
func TestSourceRunsAndRecordsNothing(t *testing.T) {
	forbidden := []string{
		// The design note's list (section 12, group 1).
		".Run(", "RecordApproval(", "Unattended", "ExpectPlan", "AcceptAgreements", "AcceptRepoKeys", "AllowElevated", "Save:", "proc.OS()",
		// The other install options a person chooses, and the process runner.
		"GroupsRemembered", "NewSource", "RetryCommand", "proc.",
	}
	calls := map[string]bool{"Run": true, "RecordApproval": true, "Attach": true, "Query": true, "WritePreview": true}
	all := ""
	for f, src := range sourceFiles(t) {
		all += src
		for _, bad := range forbidden {
			if strings.Contains(src, bad) {
				t.Errorf("%s contains %q", f, bad)
			}
		}
		if n, m := strings.Count(src, "install.Options{"), strings.Count(src, "install.Options{PlanOnly: true}"); n != m {
			t.Errorf("%s builds engine options other than PlanOnly alone", f)
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, src, 0)
		if err != nil {
			t.Fatalf("%s does not parse", f)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && calls[sel.Sel.Name] {
				t.Errorf("%s names .%s", f, sel.Sel.Name)
			}
			return true
		})
	}
	// Control: the scan reads the code that prepares.
	if !strings.Contains(all, "h.Prepare(") || !strings.Contains(all, "install.Options{PlanOnly: true}") {
		t.Fatal("the scan does not see the planner's code")
	}
}

// The planner starts no process and opens no connection itself, and it does
// not reach the agent: it imports no process, network or system-call
// package, not the process runner, and not internal/remote.
func TestImports(t *testing.T) {
	bad := func(ip string) bool {
		switch {
		case ip == "os/exec" || ip == "plugin" || ip == "unsafe" || ip == "syscall":
			return true
		case ip == "net" || strings.HasPrefix(ip, "net/"):
			return true
		case strings.HasPrefix(ip, "golang.org/x/sys/"):
			return true
		case ip == module+"/internal/proc" || ip == module+"/internal/remote" || strings.HasPrefix(ip, module+"/commands/"):
			return true
		}
		return false
	}
	imports := 0
	for f, src := range sourceFiles(t) {
		af, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s does not parse", f)
		}
		for _, imp := range af.Imports {
			ip, _ := strconv.Unquote(imp.Path.Value)
			imports++
			if bad(ip) {
				t.Errorf("%s imports %s", f, ip)
			}
		}
	}
	if imports == 0 {
		t.Fatal("control: no imports were read")
	}
}

// Test group 2: RequestFor sets only what the spec says. Groups give Groups;
// names give Names with IgnoreFile and BuiltinOnly; every other field of
// packages.Request stays zero (no file, content, policy, origin, catalog
// path, manager, target or nix bootstrap from the network).
func TestRequestForSetsOnlyTheSpecsFields(t *testing.T) {
	typ := reflect.TypeOf(packages.Request{})
	var fields []string
	for i := range typ.NumField() {
		fields = append(fields, typ.Field(i).Name)
	}
	known := []string{"File", "Groups", "Names", "Content", "Policy", "Origin", "CatalogPath", "BuiltinOnly", "IgnoreFile", "Via", "Target", "Bootstrap"}
	if !slices.Equal(fields, known) {
		t.Fatalf("packages.Request has the fields %q: decide what RequestFor gives a new one, then update this list", fields)
	}
	cases := []struct {
		spec pkgrequest.Spec
		set  map[string]any
	}{
		{groups("base", "work"), map[string]any{"Groups": []string{"base", "work"}}},
		{names("jq", "git"), map[string]any{"Names": []string{"jq", "git"}, "IgnoreFile": true, "BuiltinOnly": true}},
	}
	for _, c := range cases {
		r := reflect.ValueOf(RequestFor(c.spec))
		for i := range r.NumField() {
			name := typ.Field(i).Name
			if want, ok := c.set[name]; ok {
				if !reflect.DeepEqual(r.Field(i).Interface(), want) {
					t.Errorf("%+v: %s is %v, want %v", c.spec, name, r.Field(i).Interface(), want)
				}
			} else if !r.Field(i).IsZero() {
				t.Errorf("%+v: %s is set", c.spec, name)
			}
		}
	}
	// The lists are copies: the spec cannot change the request afterwards.
	s := names("jq")
	r := RequestFor(s)
	s.Names[0] = "git"
	g := groups("base")
	rg := RequestFor(g)
	g.Groups[0] = "work"
	if r.Names[0] != "jq" || rg.Groups[0] != "base" {
		t.Error("RequestFor shares the spec's lists")
	}
}

// A spec that is not valid (both lists, neither, an empty one) maps to a
// request the service refuses: never one that plans every group of the file.
func TestRequestForNeverPlansEverything(t *testing.T) {
	w := debianWorld(t)
	w.writeFile("version: 1\ngroups:\n  base: [jq]\n  work: [git]\n")
	for i, s := range []pkgrequest.Spec{
		{},
		{Groups: []string{}},
		{Names: []string{}},
		{Groups: []string{}, Names: []string{}},
		{Groups: []string{"base"}, Names: []string{"jq"}},
	} {
		if s.Validate() == nil {
			t.Fatalf("control: spec %d is valid", i)
		}
		res, _, err := w.planner.Service.PlanBasis(context.Background(), RequestFor(s), manager.Mode{})
		if !errors.Is(err, packages.ErrRequest) || len(res.Plan.Entries) != 0 {
			t.Errorf("spec %d: the service planned %d entries (refused as a bad request: %v)", i, len(res.Plan.Entries), errors.Is(err, packages.ErrRequest))
		}
	}
}
