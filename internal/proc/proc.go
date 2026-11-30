// Package proc starts the external programs envmgr runs and controls what
// they leave behind (phase 5 plan, section 3.1). There are two ways to run
// one: Query, for read-only questions, is detached, time limited and killed
// with everything it started; Attach, for installers only, shares the
// terminal, is waited for and is never killed.
//
// This file is the contract: callers depend on Runner, tests give their own.
package proc

import (
	"context"
	"io"
	"os"
	"time"
)

// Spec describes one program to start. Path is the absolute program; Args do
// not include it. Env is the whole environment of the child (never nil for a
// package manager). Dir is its working directory.
type Spec struct {
	Path string
	Args []string
	Env  []string
	Dir  string
	// Stdin is the child's standard input; nil is the null device.
	Stdin *os.File
	// Stdout and Stderr receive the child's output; nil discards it. Pass an
	// *os.File unwrapped so that the child gets the terminal itself. Query
	// captures standard output in Result and ignores Stdout.
	Stdout, Stderr io.Writer
	// WaitDelay is how long to wait for the output pipes after the process
	// ends; zero means the implementation's default.
	WaitDelay time.Duration
}

// Result is what a Query returned. A non-zero ExitCode is a result, not an
// error.
type Result struct {
	ExitCode int
	// Stdout is the captured standard output, cut at the implementation's
	// cap; Overflow reports that it was cut.
	Stdout   []byte
	Overflow bool
}

// Runner starts programs. An error means the program did not run to an exit
// code: it could not be started, was stopped (the context, or Query's limit)
// or its output stayed open.
type Runner interface {
	// Query runs a read-only command: detached from the terminal, standard
	// input from the null device unless s.Stdin is set, killed together with
	// everything it started when ctx ends or limit passes.
	Query(ctx context.Context, s Spec, limit time.Duration) (Result, error)
	// Attach runs an installer: no process group, session or job of its own,
	// no time limit, never killed. It waits and returns the exit code.
	Attach(s Spec) (int, error)
}
