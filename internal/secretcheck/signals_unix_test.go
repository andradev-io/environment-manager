//go:build unix

package secretcheck

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/secrets"
)

// Status, Paths and Check catch Ctrl-C, SIGTERM and SIGHUP while gopass runs
// and cancel it (the provider then kills gopass's session, see
// internal/secrets TestWithCancelSignalsStopsGopassAndWhatItStarted). The
// signal is caught, so it does not end the test process.
func TestSignalsCancelTheCheck(t *testing.T) {
	signalling := func(sig syscall.Signal) func(ctx context.Context) (secrets.StoreInfo, error) {
		return func(ctx context.Context) (secrets.StoreInfo, error) {
			if err := syscall.Kill(os.Getpid(), sig); err != nil {
				return secrets.StoreInfo{}, err
			}
			select {
			case <-ctx.Done():
				return secrets.StoreInfo{}, ctx.Err()
			case <-time.After(5 * time.Second):
				return secrets.StoreInfo{}, errors.New("not cancelled")
			}
		}
	}
	for name, sig := range map[string]syscall.Signal{"INT": syscall.SIGINT, "TERM": syscall.SIGTERM, "HUP": syscall.SIGHUP} {
		t.Run(name, func(t *testing.T) {
			g := &fakeGopass{probe: signalling(sig)}
			env := Env{Gopass: g, Environ: []string{}}
			if s := Status(context.Background(), env); s.State != Failed || !errors.Is(s.Err, context.Canceled) {
				t.Fatalf("Status after SIG%s = %+v", name, s)
			}
			if _, s := Paths(context.Background(), env); !errors.Is(s.Err, context.Canceled) {
				t.Fatalf("Paths after SIG%s = %+v", name, s)
			}
			if _, err := Check(context.Background(), env, newStore(t), CheckOptions{}); !errors.Is(err, context.Canceled) {
				t.Fatalf("Check after SIG%s = %v", name, err)
			}
		})
	}
}
