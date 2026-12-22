package mcpview

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestPreviewUse(t *testing.T) {
	env := seedViewEnv(t)
	ctx := context.Background()

	out, e := PreviewUse(ctx, env, PreviewUseIn{Name: "staging"})
	if e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(out.Set, []string{"DB_HOST", "DB_PASS"}) {
		t.Errorf("set = %v", out.Set)
	}
	if len(out.Unset) != 0 || out.Unset == nil {
		t.Errorf("unset = %#v, want empty list", out.Unset)
	}
	wantReserved := []string{"ENVMGR_PINNED", "ENVMGR_PREV_DB_HOST", "ENVMGR_PREV_DB_PASS", "ENVMGR_PROFILE", "ENVMGR_REV", "ENVMGR_VARS"}
	if !reflect.DeepEqual(out.Reserved, wantReserved) {
		t.Errorf("reserved = %v, want %v", out.Reserved, wantReserved)
	}
	if !out.HostsWouldApply || out.RemoteNames != RemoteNamesNone || out.Note == "" || out.Name != "staging" {
		t.Errorf("flags = %+v", out)
	}
	if strings.Contains(out.Note, "eval") || strings.Contains(out.Note, "Invoke-Expression") {
		t.Errorf("note holds a command: %q", out.Note)
	}

	out, e = PreviewUse(ctx, env, PreviewUseIn{Name: "staging", Scope: "env"})
	if e != nil {
		t.Fatal(e)
	}
	if out.HostsWouldApply || len(out.Set) != 2 {
		t.Errorf("env scope = %+v", out)
	}

	out, e = PreviewUse(ctx, env, PreviewUseIn{Name: "staging", Scope: "hosts"})
	if e != nil {
		t.Fatal(e)
	}
	if !out.HostsWouldApply || len(out.Set) != 0 || len(out.Reserved) != 0 || out.Set == nil {
		t.Errorf("hosts scope = %+v", out)
	}

	out, e = PreviewUse(ctx, env, PreviewUseIn{Name: "dev", Scope: "all"})
	if e != nil {
		t.Fatal(e)
	}
	if out.HostsWouldApply || !reflect.DeepEqual(out.Set, []string{"API_URL", "TOKEN"}) {
		t.Errorf("dev = %+v", out)
	}

	out, e = PreviewUse(ctx, env, PreviewUseIn{Name: "remote"})
	if e != nil {
		t.Fatal(e)
	}
	if out.RemoteNames != RemoteNamesUnknown || !reflect.DeepEqual(out.Set, []string{"LOCAL_OVERRIDE"}) {
		t.Errorf("remote = %+v", out)
	}
	out, _ = PreviewUse(ctx, env, PreviewUseIn{Name: "remote", Scope: "hosts"})
	if out.RemoteNames != RemoteNamesNone {
		t.Errorf("remote hosts scope remoteNames = %q", out.RemoteNames)
	}
}

func TestPreviewUseIgnoresProcessEnv(t *testing.T) {
	env := seedViewEnv(t)
	t.Setenv("ENVMGR_PROFILE", "other")
	t.Setenv("ENVMGR_VARS", "LEAKED_VAR")
	t.Setenv("LEAKED_VAR", "canary-value-7")
	t.Setenv("ENVMGR_PREV_LEAKED_VAR", "canary-value-7")
	out, e := PreviewUse(context.Background(), env, PreviewUseIn{Name: "dev"})
	if e != nil {
		t.Fatal(e)
	}
	s := assertNoCanary(t, "preview", out)
	if strings.Contains(s, "LEAKED_VAR") {
		t.Errorf("process environment leaked into the preview: %s", s)
	}
}

func TestPreviewUseErrors(t *testing.T) {
	env := seedViewEnv(t)
	ctx := context.Background()
	_, e := PreviewUse(ctx, env, PreviewUseIn{Name: "dev", Scope: "everything"})
	wantCode(t, "bad scope", e, CodeInvalidArgument)
	if strings.Contains(e.Message, "everything") {
		t.Errorf("scope echoed: %q", e.Message)
	}
	_, e = PreviewUse(ctx, env, PreviewUseIn{Name: "missing"})
	wantCode(t, "missing", e, CodeNotFound)
	for _, n := range append([]string{""}, badNames...) {
		_, e := PreviewUse(ctx, env, PreviewUseIn{Name: n})
		wantCode(t, fmt.Sprintf("name %q", n), e, CodeInvalidArgument)
		if n != "" && strings.Contains(e.Message, n) {
			t.Errorf("name %q echoed in %q", n, e.Message)
		}
	}

	// A stored profile with a reserved name is refused like `envmgr use` does.
	writeRawProfile(t, env, "reserved", `{"name":"reserved","vars":{"ENVMGR_X":"canary-value-7","OK":"canary-value-7"}}`)
	_, e = PreviewUse(ctx, env, PreviewUseIn{Name: "reserved"})
	wantCode(t, "reserved var", e, CodeInvalidArgument)
	assertNoCanary(t, "reserved error", e)
}
