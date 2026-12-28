// Package agentproc keeps track of the one running agent of an envmgr home:
// who runs it, how its connection is, and how another envmgr process asks it
// to stop. It also starts the agent in the background, without a terminal.
//
// Everything lives in the agent folder (<envmgr home>/agent), readable by the
// user only:
//
//   - agent-run.lock: locked by the running agent for as long as it lives. The
//     lock, not the state file, says whether an agent runs, so an agent that
//     was killed never looks alive.
//   - agent-run.json: the last State the agent wrote.
//   - agent-stop: a request to stop, naming the instance it is for.
//   - agent.log, agent.log.1: what a background agent prints.
//
// No file here holds a value, a credential or a join code.
package agentproc

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/internal/filelock"
	"github.com/andradev-io/environment-manager/internal/selected"
)

const (
	lockFile  = "agent-run.lock"
	stateFile = "agent-run.json"
	stopFile  = "agent-stop"
	// LogFile is the background agent's log, in the agent folder.
	LogFile = "agent.log"
)

// Phases of an agent.
const (
	PhaseStarting     = "starting"
	PhaseConnected    = "connected"
	PhaseDisconnected = "disconnected" // it keeps trying
	PhaseStopped      = "stopped"
	PhaseFailed       = "failed" // it ended with an error
)

// State is what the agent last wrote about itself.
type State struct {
	Instance   string    `json:"instance"` // random, new for every start
	PID        int       `json:"pid"`
	Background bool      `json:"background"`
	Version    string    `json:"version"`
	StartedAt  time.Time `json:"startedAt"`
	Phase      string    `json:"phase"`
	// Detail is the reason of a disconnect or a failure. It can hold text the
	// parent answered: escape it before printing.
	Detail string `json:"detail,omitempty"`
	// HelperPID is the process that edits the hosts file for this agent, when
	// the agent dropped its administrator rights.
	HelperPID int `json:"helperPid,omitempty"`
	// HostsEdits is true when the parent may edit the hosts file and this
	// agent can write it, itself or through the helper.
	HostsEdits bool `json:"hostsEdits,omitempty"`
}

// ErrRunning is returned by Acquire when another agent of this home runs.
var ErrRunning = errors.New("an agent is already running for this envmgr home")

// ErrNotRunning is returned by Stop when no agent runs.
var ErrNotRunning = errors.New("no agent is running")

// ErrStillRunning is returned by Stop when the agent did not end in time.
var ErrStillRunning = errors.New("the agent was asked to stop but is still running")

// lockWait covers the moment a Running check holds the lock itself.
const lockWait = time.Second

// checkWait is how long a check asks for the lock before it says an agent runs.
const checkWait = 200 * time.Millisecond

// pollEvery is how often the agent looks for a stop request, and how often
// Stop looks whether it ended.
const pollEvery = 250 * time.Millisecond

// Instance is the running agent, as this process.
type Instance struct {
	dir    string
	unlock func()

	mu    sync.Mutex
	state State
}

// Acquire makes this process the running agent of the agent folder dir, or
// returns ErrRunning. Release must be called at the end.
func Acquire(dir string, background bool, version string) (*Instance, error) {
	unlock, err := filelock.TryLockFor(filepath.Join(dir, lockFile), lockWait)
	if errors.Is(err, filelock.ErrBusy) {
		return nil, ErrRunning
	}
	if err != nil {
		return nil, err
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		unlock()
		return nil, err
	}
	i := &Instance{dir: dir, unlock: unlock, state: State{
		Instance: hex.EncodeToString(id), PID: os.Getpid(), Background: background,
		Version: version, StartedAt: time.Now().UTC(), Phase: PhaseStarting,
	}}
	if err := i.write(); err != nil {
		unlock()
		return nil, fmt.Errorf("agent state: %w", err)
	}
	return i, nil
}

func (i *Instance) write() error {
	b, err := json.Marshal(i.state)
	if err != nil {
		return err
	}
	return selected.WriteFileAtomic(filepath.Join(i.dir, stateFile), append(b, '\n'))
}

// Set records the agent's phase. A write that fails is ignored: the state is
// only shown, and the next change writes it again.
func (i *Instance) Set(phase, detail string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.state.Phase, i.state.Detail = phase, detail
	_ = i.write()
}

// SetHosts records how this agent edits the hosts file (State).
func (i *Instance) SetHosts(helperPID int, edits bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.state.HelperPID, i.state.HostsEdits = helperPID, edits
	_ = i.write()
}

// Report records what the agent's OnState says: "connected", or
// "disconnected: <reason>".
func (i *Instance) Report(s string) {
	if s == PhaseConnected {
		i.Set(PhaseConnected, "")
		return
	}
	i.Set(PhaseDisconnected, strings.TrimPrefix(s, "disconnected: "))
}

// StopRequested returns a channel that is closed once another process asked
// this instance to stop (Stop). The watch ends when done is closed.
func (i *Instance) StopRequested(done <-chan struct{}) <-chan struct{} {
	asked := make(chan struct{})
	go func() {
		t := time.NewTicker(pollEvery)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				// A request for an earlier instance is not for this one.
				if b, err := os.ReadFile(filepath.Join(i.dir, stopFile)); err == nil && strings.TrimSpace(string(b)) == i.state.Instance {
					close(asked)
					return
				}
			}
		}
	}()
	return asked
}

// Release records how the agent ended (err nil: stopped) and gives the lock
// back.
func (i *Instance) Release(err error) {
	if err != nil {
		i.Set(PhaseFailed, err.Error())
	} else {
		i.Set(PhaseStopped, "")
	}
	_ = os.Remove(filepath.Join(i.dir, stopFile))
	i.unlock()
}

// Read returns the last state in dir and whether that agent runs now. No agent
// ever ran: a zero State and false.
func Read(dir string) (State, bool, error) {
	running, err := isRunning(dir)
	if err != nil {
		return State{}, false, err
	}
	s, err := readState(dir)
	return s, running, err
}

func isRunning(dir string) (bool, error) {
	path := filepath.Join(dir, lockFile)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil // asking must not create the folder's files
	}
	// Another check holds the lock for an instant; an agent keeps it.
	unlock, err := filelock.TryLockFor(path, checkWait)
	if errors.Is(err, filelock.ErrBusy) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	unlock()
	return false, nil
}

func readState(dir string) (State, error) {
	var s State
	var err error
	// On Windows a read can fail while the agent replaces the file.
	for try := 0; try < 20; try++ {
		var b []byte
		if b, err = os.ReadFile(filepath.Join(dir, stateFile)); err == nil {
			// A damaged file counts as none: the next agent writes a new one.
			if json.Unmarshal(b, &s) != nil {
				return State{}, nil
			}
			return s, nil
		}
		if errors.Is(err, os.ErrNotExist) {
			return State{}, nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return State{}, err
}

// Stop asks the running agent of dir to stop and waits for it to end, at most
// wait. It never kills a process: a job that is being answered finishes first.
func Stop(dir string, wait time.Duration) (State, error) {
	s, running, err := Read(dir)
	if err != nil {
		return s, err
	}
	if !running {
		return s, ErrNotRunning
	}
	if s.Instance == "" {
		return s, errors.New("the running agent wrote no state; stop it in the terminal it runs in")
	}
	if err := selected.WriteFileAtomic(filepath.Join(dir, stopFile), []byte(s.Instance+"\n")); err != nil {
		return s, err
	}
	for deadline := time.Now().Add(wait); ; time.Sleep(pollEvery / 2) {
		if running, err = isRunning(dir); err != nil || !running {
			return s, err
		}
		if time.Now().After(deadline) {
			return s, ErrStillRunning
		}
	}
}
