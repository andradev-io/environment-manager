//go:build unix

package resolve

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secrets"
)

const signalHelperVar = "ENVMGR_RESOLVE_SIGNAL_HELPER"

var helperSignals = map[string]syscall.Signal{"INT": syscall.SIGINT, "TERM": syscall.SIGTERM, "HUP": syscall.SIGHUP}

// signallingProvider sends sig to the test process while "reading", then
// waits for the read to be cancelled.
type signallingProvider struct{ sig syscall.Signal }

func (p *signallingProvider) Name() string { return profile.ProviderGopass }

func (p *signallingProvider) Read(ctx context.Context, _ map[string]profile.SecretRef, _ secrets.Options) (map[string]string, error) {
	if err := syscall.Kill(os.Getpid(), p.sig); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(5 * time.Second):
		return nil, errors.New("not cancelled")
	}
}

// A never-prompt gopass runs in its own session, so a closed terminal
// (SIGHUP) or a SIGTERM to envmgr must cancel the read (the provider then
// kills gopass), and afterwards the signal must have its default effect again.
func TestReadingSecretsIsCancelledByTerminationSignals(t *testing.T) {
	for name, sig := range helperSignals {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestSignalHelperProcess$", "-test.count=1")
			cmd.Env = append(os.Environ(), signalHelperVar+"="+name)
			out, err := cmd.Output()
			if !strings.Contains(string(out), "resolve cancelled") {
				t.Fatalf("the read was not cancelled by SIG%s: %v, output %q", name, err, out)
			}
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("helper survived SIG%s after Resolve returned: %v, output %q", name, err, out)
			}
			status, ok := exitErr.Sys().(syscall.WaitStatus)
			if !ok || !status.Signaled() || status.Signal() != sig {
				t.Fatalf("helper ended with %v, want killed by SIG%s (default handling restored); output %q", exitErr, name, out)
			}
		})
	}
}

// TestSignalHelperProcess runs only as the child of the test above.
func TestSignalHelperProcess(t *testing.T) {
	sig, ok := helperSignals[os.Getenv(signalHelperVar)]
	if !ok {
		t.Skip("helper process")
	}
	r := &Resolver{Secrets: &signallingProvider{sig: sig}}
	p := profile.Profile{Name: "dev", Secrets: map[string]profile.SecretRef{"A": gopassRef("a")}}
	_, err := r.Resolve(context.Background(), p)
	if errors.Is(err, context.Canceled) {
		fmt.Println("resolve cancelled")
	}
	// The default handling must be back: this ends the process.
	_ = syscall.Kill(os.Getpid(), sig)
	time.Sleep(5 * time.Second)
	fmt.Println("still alive")
}
