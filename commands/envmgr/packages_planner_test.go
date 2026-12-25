package envmgr

import (
	"context"
	"errors"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/remoteplan"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// This test binary runs packages_planner.go's init(), so remote.PackagesPlanner
// is the real planner here. A test of this package that starts an agent, or
// otherwise reaches the planner, replaces it with useFakePackagesPlanner
// first: the real one would detect this machine and ask its package managers.

// fakePackagesPlanner answers without looking at the machine.
type fakePackagesPlanner struct{ calls int }

var errFakePlanner = errors.New("the fake planner plans nothing")

func (f *fakePackagesPlanner) Options(context.Context) (pkgrequest.Options, error) {
	f.calls++
	return pkgrequest.Options{}, nil
}

func (f *fakePackagesPlanner) Check(context.Context, pkgrequest.Spec) error {
	f.calls++
	return nil
}

func (f *fakePackagesPlanner) Plan(context.Context, pkgrequest.Spec) (pkgrequest.Plan, error) {
	f.calls++
	return pkgrequest.Plan{}, errFakePlanner
}

// useFakePackagesPlanner puts a fake in remote.PackagesPlanner for the test
// and restores the planner it replaced when the test ends.
func useFakePackagesPlanner(t *testing.T) *fakePackagesPlanner {
	t.Helper()
	prev := remote.PackagesPlanner
	t.Cleanup(func() { remote.PackagesPlanner = prev })
	f := &fakePackagesPlanner{}
	remote.PackagesPlanner = f
	return f
}

// The agent's planner is wired: remoteplan's zero Planner, which builds its
// service from the environment of each call and gives the engine the zero
// install.Host. The test never calls it.
func TestPackagesPlannerIsWired(t *testing.T) {
	p, ok := remote.PackagesPlanner.(*remoteplan.Planner)
	if !ok || p == nil {
		t.Fatalf("remote.PackagesPlanner is %T, not remoteplan's planner", remote.PackagesPlanner)
	}
	if p.Service != nil || p.Host != nil {
		t.Fatal("the agent's planner has a fixed service or host; it must be the zero Planner")
	}
}

// useFakePackagesPlanner replaces the planner for one test only.
func TestFakePackagesPlannerIsRestored(t *testing.T) {
	wired := remote.PackagesPlanner
	var fake *fakePackagesPlanner
	t.Run("with the fake", func(t *testing.T) {
		fake = useFakePackagesPlanner(t)
		if remote.PackagesPlanner != pkgrequest.Planner(fake) {
			t.Fatal("the fake planner is not in place")
		}
		if _, err := remote.PackagesPlanner.Plan(context.Background(), pkgrequest.Spec{Names: []string{"jq"}}); !errors.Is(err, errFakePlanner) || fake.calls != 1 {
			t.Fatal("the call did not reach the fake planner")
		}
	})
	if remote.PackagesPlanner != wired {
		t.Fatal("the real planner was not restored after the test")
	}
}
