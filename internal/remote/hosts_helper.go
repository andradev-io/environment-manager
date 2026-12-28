package remote

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// The hosts helper (Windows). An agent started as administrator splits in two:
// the agent itself runs with the user's normal rights, and the process that
// was started as administrator only edits the hosts file for it. They talk
// over the agent's stdin and stdout, one JSON line each way: a Job, then its
// Result.
//
// The helper trusts nothing it is sent: it takes hosts edits only and runs
// each through ExecuteJob, which checks the job, the hosts grant and the role
// again from the binding the helper read itself. So what reaches the hosts
// file is what a parent could reach before the split.

// hostsJobMax bounds one job line. A hosts job names at most 32 hosts.
const hostsJobMax = 64 << 10

// needsHostsHelper reports whether j writes the hosts file (or is the dry run
// of such a job), which is what the helper is for.
func (j Job) needsHostsHelper() bool { return j.IsHosts() && j.Op != OpHostsList }

// ServeHosts is the helper: it answers the jobs read from r on w until r ends.
// Only Store, Role, Caps and HostsFile of t are used.
func ServeHosts(r io.Reader, w io.Writer, t Target) error {
	own := Target{Store: t.Store, Role: t.Role, Caps: t.Caps, HostsFile: t.HostsFile}
	in := bufio.NewScanner(r)
	in.Buffer(make([]byte, 0, 4096), hostsJobMax)
	out := json.NewEncoder(w)
	for in.Scan() {
		if err := out.Encode(helpHosts(own, in.Bytes())); err != nil {
			return err
		}
	}
	return in.Err()
}

func helpHosts(t Target, line []byte) Result {
	var j Job
	if err := json.Unmarshal(line, &j); err != nil {
		return Result{Error: "the hosts helper got a damaged job"}
	}
	if !j.needsHostsHelper() {
		return Result{Error: fmt.Sprintf("the hosts helper does not run %q", j.Op)}
	}
	return ExecuteJob(t, j)
}

// HostsHelper is the agent's side of the connection to its helper.
type HostsHelper struct {
	mu      sync.Mutex
	out     io.Writer
	answers chan Result   // closed with gone
	gone    chan struct{} // closed when the helper ended
}

// NewHostsHelper talks to the helper that reads w and answers on r. It reads r
// until it ends, so it notices when the helper does.
func NewHostsHelper(r io.Reader, w io.Writer) *HostsHelper {
	h := &HostsHelper{out: w, answers: make(chan Result), gone: make(chan struct{})}
	go func() {
		defer close(h.gone)
		defer close(h.answers)
		for in := json.NewDecoder(r); ; {
			var res Result
			if in.Decode(&res) != nil {
				return
			}
			h.answers <- res
		}
	}()
	return h
}

// Gone is closed when the helper ended: hosts edits fail from then on.
func (h *HostsHelper) Gone() <-chan struct{} { return h.gone }

// do has the helper run j. Only the fields of a hosts job are sent, so what
// else a parent put in the job cannot make the line too long for the helper.
func (h *HostsHelper) do(j Job) Result {
	a := j.Args
	line, err := json.Marshal(Job{ID: j.ID, Op: j.Op, Args: JobArgs{
		Profile: a.Profile, IP: a.IP, Hostnames: a.Hostnames, Group: a.Group, Enable: a.Enable, DryRun: a.DryRun,
	}})
	if err != nil {
		return Result{Error: err.Error()}
	}
	if len(line) >= hostsJobMax {
		return Result{Error: "the hosts job is too long"}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	select {
	case <-h.gone:
		return Result{Code: CodePermissionDenied, Error: hostsHelperGone}
	default:
	}
	if _, err := h.out.Write(append(line, '\n')); err != nil {
		return Result{Code: CodePermissionDenied, Error: hostsHelperGone}
	}
	res, ok := <-h.answers
	if !ok {
		// The job was sent, so the edit may have been made.
		return Result{Error: "the part of the agent that edits the hosts file ended before it answered; check the hosts file on the child"}
	}
	return res
}

const hostsHelperGone = "the part of the agent that edits the hosts file has ended; on the child run `envmgr agent start` from an administrator terminal"
