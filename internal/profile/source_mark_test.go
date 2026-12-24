package profile

import (
	"reflect"
	"testing"
)

func markTestProfile() Profile {
	return Profile{
		Name:          "dev",
		Vars:          map[string]string{"A": "1"},
		Hosts:         []HostEntry{{IP: "10.0.0.1", Names: []string{"a.test"}}},
		RemoteWritten: true,
	}
}

func TestAttachSource(t *testing.T) {
	src := Source{Type: SourceConfigServer, Server: "https://cfg.example.com", App: "billing", Env: "dev"}
	p := markTestProfile()
	if !p.AttachSource(src, true) {
		t.Fatal("first attach reported no change")
	}
	if p.Source == nil || *p.Source != src || !p.SourceFromParent {
		t.Fatalf("after attach: source %+v fromParent %v", p.Source, p.SourceFromParent)
	}
	if p.AttachSource(src, true) {
		t.Fatal("same source and mark reported a change")
	}
	if !p.AttachSource(src, false) || p.SourceFromParent {
		t.Fatal("changing only the mark must report a change and clear it")
	}
	other := src
	other.Env = "prod"
	if !p.AttachSource(other, false) || p.Source.Env != "prod" {
		t.Fatal("another source must report a change")
	}
	// The stored source is a copy, not the caller's value.
	other.Env = "x"
	if p.Source.Env != "prod" {
		t.Fatal("AttachSource kept a reference to the caller's value")
	}
	want := markTestProfile()
	if !reflect.DeepEqual(p.Vars, want.Vars) || !reflect.DeepEqual(p.Hosts, want.Hosts) || !p.RemoteWritten {
		t.Fatal("AttachSource touched vars, hosts or RemoteWritten")
	}
}

func TestDetachSource(t *testing.T) {
	p := markTestProfile()
	if p.DetachSource() {
		t.Fatal("detach of a profile without source reported a change")
	}
	p.AttachSource(Source{Type: SourceConfigServer, Server: "https://a.test", App: "a", Env: "b"}, true)
	if !p.DetachSource() || p.Source != nil || p.SourceFromParent {
		t.Fatalf("detach left %+v %v", p.Source, p.SourceFromParent)
	}
	if !reflect.DeepEqual(p.Vars, markTestProfile().Vars) || !p.RemoteWritten {
		t.Fatal("DetachSource touched vars or RemoteWritten")
	}
}

func TestAcceptParentValues(t *testing.T) {
	p := markTestProfile()
	p.AttachSource(Source{Type: SourceConfigServer, Server: "https://a.test", App: "a", Env: "b"}, true)
	if !p.AcceptParentValues() || p.RemoteWritten {
		t.Fatal("accept did not clear RemoteWritten")
	}
	if p.AcceptParentValues() {
		t.Fatal("second accept reported a change")
	}
	if p.Source == nil || !p.SourceFromParent || p.Vars["A"] != "1" {
		t.Fatal("accept touched the source, the mark or vars")
	}
}

func TestValidateRefusesMarkWithoutSource(t *testing.T) {
	p := Profile{Name: "dev", SourceFromParent: true}
	if p.Validate() == nil {
		t.Fatal("SourceFromParent without Source passed Validate")
	}
	p.AttachSource(Source{Type: SourceConfigServer, Server: "https://a.test", App: "a", Env: "b"}, true)
	if err := p.Validate(); err != nil {
		t.Fatalf("parent-set source: %v", err)
	}
}
