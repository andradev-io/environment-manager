package agentproc

import (
	"os"
	"os/exec"

	"github.com/andradev-io/environment-manager/internal/shell"
)

// Child is a process Launch started.
type Child struct {
	PID int
	// Exited is closed when the process ended while this process still runs.
	Exited <-chan struct{}
}

// Launch starts exe with args without a terminal, so that it outlives the one
// this process runs in. It gets no input and its output is dropped: the agent
// writes its own log. Its folder is the user's home, so it keeps no other
// folder busy.
func Launch(exe string, args []string) (*Child, error) {
	home, err := os.UserHomeDir()
	if err == nil {
		_, err = os.Stat(home) // a service account's home may not exist
	}
	if err != nil {
		home = os.TempDir()
	}
	// The profile active in this terminal, and its values, end with it.
	env := shell.CleanEnviron(os.Environ())
	start := func(attr attributes) (*exec.Cmd, error) {
		cmd := exec.Command(exe, args...)
		cmd.Dir, cmd.Env = home, env
		cmd.SysProcAttr = attr
		return cmd, cmd.Start()
	}
	var cmd *exec.Cmd
	for _, attr := range detached() {
		if cmd, err = start(attr); err == nil {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	return &Child{PID: cmd.Process.Pid, Exited: exited}, nil
}
