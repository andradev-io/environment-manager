package installcmd

import (
	"slices"
	"testing"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/spf13/cobra"
)

func TestPendingCompletesOpenRequestIDs(t *testing.T) {
	p := newPendingWorld(t)
	open := p.put(p.record(pkgrequest.Spec{Names: []string{"git"}}, nil))
	closed := p.record(pkgrequest.Spec{Names: []string{"git"}}, nil)
	closed.State = pkgrequest.StateRejected
	p.put(closed)

	for _, sub := range []string{"show", "approve", "reject"} {
		command, _, err := testRoot(p).Find([]string{"packages", "pending", sub})
		if err != nil {
			t.Fatal(err)
		}
		got, directive := command.ValidArgsFunction(command, nil, "")
		if !slices.Equal(got, []string{open.ID}) || directive != cobra.ShellCompDirectiveNoFileComp {
			t.Errorf("%s: got %q :%d, want %q", sub, got, directive, open.ID)
		}
	}
}
