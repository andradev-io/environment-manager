package tray

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// ErrUnsupported is returned on every platform but Windows.
var ErrUnsupported = errors.New("tray is only supported on Windows")

// ErrAlreadyRunning is returned when a tray for the same envmgr home runs.
var ErrAlreadyRunning = errors.New("the envmgr tray is already running")

// Options configure the tray app.
type Options struct {
	Store *profile.Store // profiles and selection home
	Exe   string         // envmgr binary (Open TUI, Start with Windows)
	Poll  time.Duration  // refresh interval (default 2s)
	Log   io.Writer      // debug log (nil = none)
	// HostsFile is passed to the elevated `hosts apply` (--file) when set: the
	// caller's ENVMGR_HOSTS_FILE, since an elevated process does not inherit
	// this environment. "" = the system hosts file.
	HostsFile string
}

// AgentDirFor is the agent folder of the envmgr home (Options.Store.Dir): the
// folder remote.AgentDir names for that home, whose package request store
// the poll reads.
func AgentDirFor(home string) string { return filepath.Join(home, "agent") }

// AutostartValue is the registry value name under HKCU\...\Run.
const AutostartValue = "envmgr-tray"

// MutexName returns the single-instance mutex name for an envmgr home: one
// tray per home (so a test home does not collide with the user's tray).
func MutexName(home string) string {
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(home))))
	return `Local\envmgr-tray-` + hex.EncodeToString(sum[:8])
}

// AutostartCommand is the command line stored for "Start with Windows".
func AutostartCommand(exe string) string { return `"` + exe + `" tray` }

// PowerShellTUICommand is the -Command argument that runs the TUI in a new
// PowerShell window. exe goes through shell.PowerShellArg: doubling ' alone
// would let a path holding a typographic quote (U+2018-U+201B, which
// PowerShell also reads as a quote) end the literal and run the rest.
func PowerShellTUICommand(exe string) string {
	return "& " + shell.PowerShellArg(exe) + " tui"
}

// WTArgs are the Windows Terminal arguments that open a tab running the TUI
// (";" separates wt commands, so it is escaped).
func WTArgs(exe string) []string {
	return []string{"new-tab", "--title", "envmgr", strings.ReplaceAll(exe, ";", `\;`), "tui"}
}

// pendingArgs are the envmgr arguments that open the approval of request id:
// `packages pending approve <id> --pause` (--pause keeps the console open
// until Enter, so the person sees the result).
func pendingArgs(id string) []string {
	return []string{"packages", "pending", "approve", id, "--pause"}
}

// WTPendingArgs are the Windows Terminal arguments that open a tab running
// the approval of request id (";" separates wt commands, so it is escaped in
// the path as WTArgs does). The caller checks id (pkgrequest.ValidRequestID)
// first; OpenPendingApproval does.
func WTPendingArgs(exe, id string) []string {
	return append([]string{"new-tab", "--title", "envmgr", strings.ReplaceAll(exe, ";", `\;`)}, pendingArgs(id)...)
}

// PowerShellPendingCommand is the -Command argument that runs the approval
// of request id in a new PowerShell console. exe goes through
// shell.PowerShellArg, as in PowerShellTUICommand; id is 32 lower-case hex
// digits (checked by the caller), which PowerShell reads as a bare word.
func PowerShellPendingCommand(exe, id string) string {
	return "& " + shell.PowerShellArg(exe) + " " + strings.Join(pendingArgs(id), " ")
}

// ReadRequests reads into st what the poll shows of the package requests of
// the agent folder agentDir: the store's records as stored, the current
// binding's id, the parent's label, and now. It only reads (Store.List runs
// no sweep and writes nothing) and is lenient: when the binding or the store
// cannot be read (missing, damaged, written by a newer envmgr), st gets no
// request and the error is returned for the debug log (a fixed text without
// a path). With no binding there is nothing to show and no error.
func ReadRequests(st *State, agentDir string, now time.Time) error {
	st.Requests, st.BindingID, st.Parent, st.Now = nil, "", "", now
	if agentDir == "" {
		return nil
	}
	bid, err := remote.CurrentBindingID(agentDir)
	if err != nil || bid == "" {
		return err
	}
	recs, err := remote.PackagesStore(agentDir).List()
	if err != nil {
		return err
	}
	st.Requests, st.BindingID = recs, bid
	if b, err := remote.LoadBinding(agentDir); err == nil && pkgrequest.BindingIDOf(b.Credential) == bid {
		st.Parent = b.Parent
	}
	return nil
}

// ElevatedApplyArgs are the envmgr arguments of the elevated window that
// "Apply hosts (asks for administrator)..." starts. An elevated process does
// not inherit this process's environment, so the envmgr home (profiles and
// hosts-applied.json) and a hosts file override (ENVMGR_HOSTS_FILE, "" for
// the system file) are passed explicitly; --pause keeps the window open so
// the user sees the result.
func ElevatedApplyArgs(home, hostsFile, profile string) []string {
	args := []string{"hosts", "apply", profile, "--home", home}
	if hostsFile != "" {
		args = append(args, "--file", hostsFile)
	}
	return append(args, "--pause")
}

// WindowsCommandLine joins args into one Windows command line (the
// lpParameters of ShellExecute), quoting each argument the way the C runtime
// and Go's os.Args parsing read it back (same rules as syscall.EscapeArg).
func WindowsCommandLine(args []string) string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		out = append(out, escapeArg(a))
	}
	return strings.Join(out, " ")
}

func escapeArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			slashes++
		case '"':
			b.WriteString(strings.Repeat(`\`, slashes+1))
			slashes = 0
		default:
			slashes = 0
		}
		b.WriteByte(c)
	}
	b.WriteString(strings.Repeat(`\`, slashes))
	b.WriteByte('"')
	return b.String()
}
