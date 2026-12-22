package configsrc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// blockKeyring makes every credential-store read wait until the test ends,
// ignoring any context (like a locked Secret Service waiting on its dialog).
func blockKeyring(t *testing.T) <-chan struct{} {
	t.Helper()
	release := make(chan struct{})
	started := make(chan struct{}, 8)
	saved := keyringGet
	keyringGet = func(string, string) (string, error) {
		started <- struct{}{}
		<-release
		// Not ErrNotFound: the lookup must stop here and not read keyringGet
		// again while the cleanup restores it.
		return "", errors.New("released")
	}
	t.Cleanup(func() {
		close(release)
		keyringGet = saved
	})
	return started
}

func TestFindKeyContextGivesUpOnAHungKeyStore(t *testing.T) {
	t.Setenv(EnvAPIKey, "")
	started := blockKeyring(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	begin := time.Now()
	_, _, err := FindKeyContext(ctx, "https://s", "a", "b")
	if elapsed := time.Since(begin); elapsed > 2*time.Second {
		t.Fatalf("took %s", elapsed)
	}
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), EnvAPIKey) {
		t.Fatalf("err = %v", err)
	}
	select {
	case <-started:
	default:
		t.Fatal("the store was never asked")
	}
}

func TestFindKeyContextCancel(t *testing.T) {
	t.Setenv(EnvAPIKey, "")
	started := blockKeyring(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	_, _, err := FindKeyContext(ctx, "https://s", "a", "b")
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("err = %v", err)
	}
}

// The environment override answers at once, even with an ended context, and
// the store is not read.
func TestFindKeyContextEnvOverrideIsImmediate(t *testing.T) {
	started := blockKeyring(t)
	t.Setenv(EnvAPIKey, " fromenv ")
	t.Setenv(EnvServer, "https://s")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	k, from, err := FindKeyContext(ctx, "https://s", "a", "b")
	if err != nil || k != "fromenv" || !strings.Contains(from, EnvAPIKey) {
		t.Fatalf("%q %q %v", k, from, err)
	}
	select {
	case <-started:
		t.Fatal("the store was read")
	default:
	}
}

func TestFindKeyContextAnswersLikeFindKey(t *testing.T) {
	keyring.MockInit()
	t.Setenv(EnvAPIKey, "")
	if _, _, err := FindKeyContext(context.Background(), "https://s", "a", "b"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("want ErrNoKey, got %v", err)
	}
	if err := SaveKey("https://s", "a", "b", "specific"); err != nil {
		t.Fatal(err)
	}
	if k, _, err := FindKeyContext(context.Background(), "https://s", "a", "b"); err != nil || k != "specific" {
		t.Fatalf("%q %v", k, err)
	}
}

func TestAwaitKeyDoesNotStartAfterTheContextEnded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	_, _, err := AwaitKey(ctx, func() (string, string, error) { called = true; return "k", "x", nil })
	if called || !errors.Is(err, context.Canceled) {
		t.Fatalf("called=%v err=%v", called, err)
	}
}
