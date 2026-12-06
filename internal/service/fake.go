package service

import (
	"fmt"
	"sync"
	"time"
)

// FakeCall records one call to a FakeManager method.
type FakeCall struct {
	Method string   // "Install", "Uninstall", "Status"
	Name   string   // service name
	Config *Config  // non-nil only for Install
}

// FakeManager is an in-memory Manager for tests. It records every call and
// lets tests configure per-name statuses and errors. No real OS APIs are used.
type FakeManager struct {
	mu       sync.Mutex
	Calls    []FakeCall
	Statuses map[string]Status // returned by Status; zero value means not installed
	Errors   map[string]error  // keyed by "method:name"; when present, the call returns this error
}

// NewFakeManager returns a ready-to-use FakeManager.
func NewFakeManager() *FakeManager {
	return &FakeManager{
		Statuses: make(map[string]Status),
		Errors:   make(map[string]error),
	}
}

func (f *FakeManager) record(c FakeCall) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, c)
}

func (f *FakeManager) err(method, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Errors[method+":"+name]
}

// Install records the call and stores a default installed+stopped status.
func (f *FakeManager) Install(cfg Config) error {
	f.record(FakeCall{Method: "Install", Name: cfg.Name, Config: &cfg})
	if e := f.err("Install", cfg.Name); e != nil {
		return e
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Statuses[cfg.Name]; !ok {
		f.Statuses[cfg.Name] = Status{Installed: true, Running: false, Mode: cfg.Mode}
	}
	return nil
}

// Uninstall records the call and removes the status entry.
func (f *FakeManager) Uninstall(name string) error {
	f.record(FakeCall{Method: "Uninstall", Name: name})
	if e := f.err("Uninstall", name); e != nil {
		return e
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Statuses, name)
	return nil
}

// Status records the call and returns the configured status or a not-installed zero.
func (f *FakeManager) Status(name string) (Status, error) {
	f.record(FakeCall{Method: "Status", Name: name})
	if e := f.err("Status", name); e != nil {
		return Status{}, e
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.Statuses[name]
	if !ok {
		return Status{}, nil
	}
	return s, nil
}

// SetStatus configures what Status returns for name.
func (f *FakeManager) SetStatus(name string, s Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Statuses[name] = s
}

// SetError configures an error for a specific method and name.
func (f *FakeManager) SetError(method, name string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Errors[method+":"+name] = err
}

// CallCount returns how many times method was called for name.
func (f *FakeManager) CallCount(method, name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.Calls {
		if c.Method == method && c.Name == name {
			n++
		}
	}
	return n
}

// LastInstallConfig returns the Config from the most recent Install call for name,
// or nil if Install was never called for that name.
func (f *FakeManager) LastInstallConfig(name string) *Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.Calls) - 1; i >= 0; i-- {
		if f.Calls[i].Method == "Install" && f.Calls[i].Name == name {
			return f.Calls[i].Config
		}
	}
	return nil
}

// Compile-time check.
var _ Manager = (*FakeManager)(nil)

// Ensure fmt is used (for potential error formatting in future extensions).
var _ = fmt.Sprintf
var _ = time.Now