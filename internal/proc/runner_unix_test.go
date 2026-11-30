//go:build unix

package proc

import (
	"context"
	"errors"
	"strconv"
	"syscall"
	"testing"
)

// Attach must leave the child in envmgr's process group (the terminal's
// foreground group), so that Ctrl-C reaches it and it can read the terminal;
// Query must give it a session of its own.
func TestAttachStaysInTheCallersProcessGroup(t *testing.T) {
	var out bytesWriter
	s := helperSpec(t, "pgrp")
	s.Stdout = &out
	if code, err := OS().Attach(s); code != 0 || err != nil {
		t.Fatalf("Attach = %d, %v", code, err)
	}
	if got, want := string(out), strconv.Itoa(syscall.Getpgrp()); got != want {
		t.Fatalf("attached child's process group = %s; want envmgr's %s", got, want)
	}

	res, err := OS().Query(context.Background(), helperSpec(t, "pgrp"), testLimit)
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Stdout) == strconv.Itoa(syscall.Getpgrp()) {
		t.Fatal("a query child stayed in envmgr's process group")
	}
}

func TestSignalIsToldFromAnExitCode(t *testing.T) {
	if code, err := OS().Attach(helperSpec(t, "selfkill")); code != -1 || !errors.Is(err, ErrSignaled) {
		t.Fatalf("Attach = %d, %v; want -1, ErrSignaled", code, err)
	}
	if _, err := OS().Query(context.Background(), helperSpec(t, "selfkill"), testLimit); !errors.Is(err, ErrSignaled) {
		t.Fatalf("Query err = %v; want ErrSignaled", err)
	}
}

type bytesWriter []byte

func (b *bytesWriter) Write(p []byte) (int, error) {
	*b = append(*b, p...)
	return len(p), nil
}
