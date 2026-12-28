package remote

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/profile"
)

const bindingFile = "parent.json"

var (
	// ErrNotBound means this machine has not joined a parent.
	ErrNotBound = errors.New("this machine is not connected to a parent (run `envmgr join <code>`)")
	// ErrAlreadyBound means this machine already has a parent.
	ErrAlreadyBound = errors.New("this machine is already bound to a parent (use --force to replace it, or `envmgr agent leave`)")
	// ErrRevoked means the parent rejected this child's credential.
	ErrRevoked = errors.New("the parent revoked this machine's access (run `envmgr join` with a new code to reconnect)")
	// ErrInviteExpired means the join code's expiry has passed.
	ErrInviteExpired = errors.New("join code has expired; ask the parent for a new one")
)

// JoinCode is what a parent hands to a child: base64url(JSON).
type JoinCode struct {
	Addr   string `json:"addr"`
	FP     string `json:"fp"`
	Secret string `json:"secret"`
	Name   string `json:"name,omitempty"`
	Exp    int64  `json:"exp"` // unix seconds
}

// Encode returns the code as unpadded base64url JSON.
func (c JoinCode) Encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeJoinCode parses and validates a join code.
func DecodeJoinCode(s string) (JoinCode, error) {
	s = strings.TrimRight(strings.TrimSpace(s), "=")
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) > 4096 {
		return JoinCode{}, errors.New("invalid join code")
	}
	var c JoinCode
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return JoinCode{}, errors.New("invalid join code")
	}
	if err := ValidAddress(c.Addr); err != nil {
		return JoinCode{}, fmt.Errorf("invalid join code: %w", err)
	}
	fp, err := NormalizeFingerprint(c.FP)
	if err != nil {
		return JoinCode{}, fmt.Errorf("invalid join code: %w", err)
	}
	c.FP = fp
	if !validSecret(c.Secret) {
		return JoinCode{}, errors.New("invalid join code: bad secret")
	}
	if c.Name != "" && !profile.ValidName(c.Name) {
		return JoinCode{}, errors.New("invalid join code: bad name")
	}
	return c, nil
}

// Binding is the child's single parent, saved in <agent dir>/parent.json (0600).
type Binding struct {
	Parent      string    `json:"parent"` // parent's label
	Addr        string    `json:"addr"`
	Fingerprint string    `json:"fingerprint"`
	Credential  string    `json:"credential"` // this child's own credential
	Name        string    `json:"name"`       // this child's agent name at the parent
	Role        Role      `json:"role"`
	Caps        []string  `json:"caps,omitempty"` // extra grants from the parent, e.g. CapHosts
	EnrolledAt  time.Time `json:"enrolledAt"`
	// Allowed are the child-local allowances (LocalCaps) the person at this
	// machine gave with `envmgr agent allow` (allow.go). They belong to this
	// binding: a leave or a new join drops them. An older envmgr ignores the
	// field.
	Allowed []LocalAllowance `json:"allowed,omitempty"`
	// otherAllowed are the entries of "allowed" in parent.json for
	// capabilities this envmgr does not know, as they were read; they are
	// never evaluated and are written back unchanged (UnmarshalJSON,
	// MarshalJSON in allow.go).
	otherAllowed []json.RawMessage
}

// LoadBinding reads parent.json from dir. Allowances for a capability this
// envmgr does not know are ignored (a newer envmgr's), not refused, and kept
// in the file when it is written again (Binding.UnmarshalJSON).
//
// The file is read as readStateFile reads the hub's state files: allow,
// deny, join and the reconcile replace it (writeFileAtomic), and on Windows
// a read at the instant of that rename is refused or told that the file does
// not exist; both are asked again while the replace is under way, so only a
// file that is really gone reads as ErrNotBound.
func LoadBinding(dir string) (*Binding, error) {
	b, err := readStateFile(filepath.Join(dir, bindingFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotBound
	}
	if err != nil {
		return nil, err
	}
	var bd Binding
	if err := json.Unmarshal(b, &bd); err != nil {
		return nil, fmt.Errorf("%s: %w", bindingFile, err)
	}
	if ValidAddress(bd.Addr) != nil || !validSecret(bd.Credential) || !bd.Role.Valid() || !ValidCaps(bd.Caps) {
		return nil, fmt.Errorf("%s is malformed; run `envmgr agent leave` and join again", bindingFile)
	}
	if bd.Fingerprint, err = NormalizeFingerprint(bd.Fingerprint); err != nil {
		return nil, err
	}
	return &bd, nil
}

// SaveBinding writes parent.json (0600, atomic). A read-modify-write of the
// file holds the binding lock (allow.go); Join takes it itself.
func SaveBinding(dir string, b *Binding) error {
	return writeJSONFile(filepath.Join(dir, bindingFile), b)
}

// RemoveBinding deletes parent.json, and with it the local allowances, under
// the binding lock, then cancels the open package requests of that binding
// that are not running (cancelled, left). It is the last step of a leave,
// after the parent was told (or could not be): it waits for the lock longer
// than allow or deny, and when the lock stays busy it removes nothing,
// cancels nothing, and its error (matching ErrBindingBusy) says to run leave
// again. The error says nothing about the parent; the caller knows whether it
// was told and says so.
func RemoveBinding(dir string) error {
	if _, err := os.Lstat(filepath.Join(dir, bindingFile)); errors.Is(err, os.ErrNotExist) {
		return ErrNotBound
	}
	unlock, err := lockBinding(dir, bindingLockWaitLong, false)
	if errors.Is(err, ErrBindingBusy) {
		return &bindingBusyError{"another envmgr is changing this machine's parent binding, so the local binding was not removed; run `envmgr agent leave` again"}
	}
	if err != nil {
		return err
	}
	// the binding that leaves (CurrentBindingID takes no lock); "" when it
	// cannot be read, and its records end binding_changed at the next write
	bid, _ := CurrentBindingID(dir)
	err = os.Remove(filepath.Join(dir, bindingFile))
	unlock()
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotBound
	}
	if err != nil {
		return err
	}
	// The open package requests of the binding that left end now (left),
	// under the request-store lock alone: the binding lock was released.
	// Best effort: when this write fails, the next writer cancels them
	// (binding_changed).
	_, _ = cancelLeft(dir, bid)
	return nil
}

// Join enrolls this machine with the parent described by code and saves the
// binding in dir. The parent's certificate must match the code's fingerprint.
// A machine is bound to exactly one parent: an existing binding is an error
// unless force is set (then the old parent is notified best-effort).
func Join(ctx context.Context, dir, code, name string, force bool) (*Binding, error) {
	jc, err := DecodeJoinCode(code)
	if err != nil {
		return nil, err
	}
	if time.Now().Unix() >= jc.Exp {
		return nil, ErrInviteExpired
	}
	if name != "" && !profile.ValidName(name) {
		return nil, fmt.Errorf("invalid name %q", name)
	}
	old, err := LoadBinding(dir)
	switch {
	case err == nil && !force:
		return nil, ErrAlreadyBound
	case err != nil && !errors.Is(err, ErrNotBound) && !force:
		return nil, err
	}
	c, err := pinnedClient(jc.FP, 30*time.Second)
	if err != nil {
		return nil, err
	}
	var resp EnrollResponse
	_, err = doJSON(ctx, c, http.MethodPost, "https://"+jc.Addr+"/v1/enroll", "", enrollRequest{Secret: jc.Secret, Name: name}, &resp)
	if err != nil {
		if StatusOf(err) == http.StatusUnauthorized {
			return nil, errors.New("the parent rejected the join code (already used, expired or cancelled)")
		}
		return nil, err
	}
	if !validSecret(resp.Credential) || !profile.ValidName(resp.Name) || !resp.Role.Valid() || !ValidCaps(resp.Caps) {
		return nil, errors.New("invalid enrollment response from parent")
	}
	if old != nil {
		if a, err := newLink(old); err == nil {
			_ = a.Leave(ctx)
		}
	}
	// A new binding starts without local allowances: they were consent for
	// the old parent only.
	b := &Binding{Parent: resp.Parent, Addr: jc.Addr, Fingerprint: jc.FP, Credential: resp.Credential, Name: resp.Name, Role: resp.Role, Caps: resp.Caps, EnrolledAt: time.Now().UTC()}
	// The network part is done, so the lock is waited for longer than allow
	// or deny do; only the final write runs under it.
	unlock, err := lockBinding(dir, bindingLockWaitLong, true)
	if errors.Is(err, ErrBindingBusy) {
		return nil, &bindingBusyError{"the new parent already enrolled this machine; revoke it there and join again"}
	}
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := SaveBinding(dir, b); err != nil {
		return nil, err
	}
	return b, nil
}

// Agent is the child-side loop: it long-polls its parent and executes the
// allow-listed jobs against the local store.
type Agent struct {
	b     *Binding
	store *profile.Store
	log   *log.Logger
	http  *http.Client
	// OnState, if set, is called with "connected" / "disconnected: <err>".
	OnState func(string)
	// MaxBackoff caps the reconnect delay (default 60s).
	MaxBackoff time.Duration
	// HostsFile is this machine's hosts file for granted hosts.* jobs
	// (default: hosts.ResolvePath, i.e. $ENVMGR_HOSTS_FILE or the system file).
	// It is never taken from the network.
	HostsFile string
	// HostsHelper edits the hosts file for an agent that dropped its
	// administrator rights (Target.HostsHelper); nil: this process does.
	HostsHelper *HostsHelper
	// HomeDir is the envmgr home directory for inventory collection
	// (NewAgent sets it to the store's folder).
	HomeDir string
	// BindingDir is the folder of parent.json (the agent folder), set by
	// `envmgr agent run`. Every dotfiles job reads parent.json there again
	// (waiting for an `agent allow` under way) and needs this agent's
	// credential plus a dotfiles allowance in it; empty means every dotfiles
	// job answers CodeNotGranted. The reconcile narrows the allowances there.
	BindingDir string
	// Privileged is true when the agent runs as root (Unix), elevated or as a
	// service (Windows); every dotfiles job then answers CodePrivileged and
	// the inventory carries no dotfiles detail. NewAgent sets it from
	// DetectPrivileged.
	Privileged bool
	// ReconcileInterval is how often the agent checks, besides on connect,
	// whether its parent still lists the local allowances (default 10
	// minutes; only with a BindingDir).
	ReconcileInterval time.Duration
	// InventoryInterval is how often the agent uploads inventory when
	// unchanged (default 10 minutes). Zero disables periodic uploads.
	InventoryInterval time.Duration
	// omitDetail is set when the parent took an inventory only without the
	// dotfiles detail (a parent older than phase E decodes strictly): until
	// the agent reconnects, uploads and inventory job results leave it out
	// (rememberOmitted).
	omitDetail atomic.Bool
	// omitConfig is set when the parent took an inventory only without the
	// config blocks (a parent older than phase G decodes strictly): until the
	// agent reconnects, uploads and inventory job results leave every block
	// out (rememberOmitted).
	omitConfig atomic.Bool
	// dotfiles overrides the dotfiles service of dotfiles jobs and the
	// inventory detail (tests); nil is the one `envmgr dotfiles` builds.
	dotfiles *dotfiles.Service
	// reconcileHook is called between the steps of a reconcile (tests).
	reconcileHook func(stage string)
	// packages is the package request state of this agent's jobs (phase F):
	// NewAgent gives it PackagesPlanner; its request store is the one of
	// BindingDir (PackagesStore), attached at first use (packagesState),
	// since BindingDir is set after NewAgent. Tests may set it before Run.
	packages     *PackagesState
	packagesOnce sync.Once
	// packagesBindingID is the binding id (pkgrequest.BindingIDOf) of the
	// credential this agent runs with: a request it stores records it, and
	// the report loop sends only records that carry it.
	packagesBindingID string
	// packagesReportEvery is the report loop's scan (default
	// pkgrequest.ReportEvery; tests shorten it).
	packagesReportEvery time.Duration
	// lastInventoryHash tracks the last uploaded hash so unchanged
	// inventories can be skipped.
	lastInventoryHash string
	// inventoryDirty is set by MarkInventoryDirty and cleared after a
	// forced upload. It exists only for observability; the channel is the
	// real signal. Written cross-goroutine, so guarded by atomic.
	inventoryDirty atomic.Bool
	// InventoryDirtyCh signals that local state changed and the next
	// inventory upload should be forced. Buffered(1) so callers never
	// block; multiple mutations within one loop iteration collapse into
	// one upload. The agent signals it after every parent job that changed
	// this machine; other callers (TUI, tray, local commands) may use
	// MarkInventoryDirty to signal without coupling to agent internals.
	InventoryDirtyCh chan struct{}
}

// NewAgent returns the loop for binding b. HomeDir is the store's folder (the
// envmgr home) and Privileged comes from DetectPrivileged; BindingDir is left
// for the caller (`envmgr agent run`) to set.
func NewAgent(b *Binding, store *profile.Store, logger *log.Logger) (*Agent, error) {
	if logger == nil {
		logger = discardLogger()
	}
	c, err := pinnedClient(b.Fingerprint, 60*time.Second)
	if err != nil {
		return nil, err
	}
	hostsFile, _ := hosts.ResolvePath("")
	home := ""
	if store != nil {
		home = store.Dir
	}
	return &Agent{
		b:                 b,
		store:             store,
		log:               logger,
		http:              c,
		MaxBackoff:        60 * time.Second,
		HostsFile:         hostsFile,
		HomeDir:           home,
		Privileged:        DetectPrivileged(),
		InventoryDirtyCh:  make(chan struct{}, 1),
		packages:          NewPackagesState(PackagesPlanner, nil),
		packagesBindingID: pkgrequest.BindingIDOf(b.Credential),
	}, nil
}

// packagesState is the agent's package request state, its request store
// attached the first time: the store of BindingDir (PackagesStore), so the
// records, their lock and the run lock live beside parent.json, where
// `envmgr packages pending` finds them. Without a BindingDir it has no store,
// and every packages job answers packages_unavailable. Its log is the
// agent's.
func (a *Agent) packagesState() *PackagesState {
	a.packagesOnce.Do(func() {
		st := a.packages
		if st == nil {
			return
		}
		if st.store == nil && a.BindingDir != "" {
			st.store = PackagesStore(a.BindingDir)
		}
		if st.logf == nil && a.log != nil {
			st.logf = a.log.Printf
		}
	})
	return a.packages
}

// DetectPrivileged reports whether this process runs as root (Unix) or with
// an elevated token (Windows, which includes a service running as
// LocalSystem). Links made by such an agent would land in the wrong home
// folder with the wrong owner, so it refuses every dotfiles job.
func DetectPrivileged() bool {
	p := platform.DetectSystem(context.Background(), os.Environ()).Privilege
	return p.Root || p.Elevated
}

// target is what this agent's jobs run against. Its Allowance checks the
// local capability it is asked about, in parent.json read again, for the
// credential this agent runs with.
func (a *Agent) target() Target {
	dir, cred := a.BindingDir, a.b.Credential
	return Target{
		Store:       a.store,
		Role:        a.b.Role,
		Caps:        a.b.Caps,
		HostsFile:   a.HostsFile,
		HostsHelper: a.HostsHelper,
		Allowance:   func(c string) (bool, error) { return allowanceSettled(dir, cred, c) },
		Privileged:  a.Privileged,
		Dotfiles:    a.dotfiles,
		Packages:    a.packagesState(),
		BindingID:   a.packagesBindingID,
	}
}

// MarkInventoryDirty signals that local state changed and the next inventory
// upload should be forced. It is safe to call from any goroutine and never
// blocks; concurrent calls within one agent-loop iteration collapse into a
// single upload.
func (a *Agent) MarkInventoryDirty() {
	a.inventoryDirty.Store(true)
	select {
	case a.InventoryDirtyCh <- struct{}{}:
	default:
	}
}

func (a *Agent) url(path string) string { return "https://" + a.b.Addr + path }

// Ping checks the credential with the parent and returns what it granted.
func (a *Agent) Ping(ctx context.Context) (AgentInfo, error) {
	var info AgentInfo
	_, err := doJSON(ctx, a.http, http.MethodGet, a.url("/v1/agent/ping"), a.b.Credential, nil, &info)
	if StatusOf(err) == http.StatusUnauthorized {
		return info, ErrRevoked
	}
	return info, err
}

// Leave tells the parent to forget this child (best effort by callers).
func (a *Agent) Leave(ctx context.Context) error {
	_, err := doJSON(ctx, a.http, http.MethodPost, a.url("/v1/agent/leave"), a.b.Credential, nil, nil)
	return err
}

// revokeConfirmDelay is how long the child waits before it asks again after
// the parent refused its credential (confirmRevoked).
const revokeConfirmDelay = 500 * time.Millisecond

// confirmRevoked checks a refusal (401) again before the child gives up for
// good: a revocation is permanent, so a ping after a short pause is refused
// too (ErrRevoked). A ping that passes means the parent refused this machine
// by mistake for a moment (an older parent did, when a read of its state met
// a rewrite of it on Windows): the loop goes on (nil). Any other outcome is
// an ordinary error; the loop reconnects and checks again.
func (a *Agent) confirmRevoked(ctx context.Context) error {
	_, err := a.recheckCredential(ctx)
	return err
}

// recheckCredential is confirmRevoked that also returns the answer of the
// ping that passed (the parent's info, its caps list included); on an error
// the info is empty.
func (a *Agent) recheckCredential(ctx context.Context) (AgentInfo, error) {
	t := time.NewTimer(revokeConfirmDelay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return AgentInfo{}, ctx.Err()
	case <-t.C:
	}
	info, err := a.Ping(ctx)
	if err != nil {
		return AgentInfo{}, err
	}
	a.log.Printf("the parent refused this machine's credential once, then accepted it again; going on")
	return info, nil
}

// Run polls until ctx is cancelled (returns nil) or the parent revokes this
// child (returns ErrRevoked): the parent refused the credential twice, half
// a second apart (confirmRevoked). Network errors reconnect with capped
// exponential backoff. When CapInventory is granted, the agent uploads a
// full inventory on connect, after every parent job that changed this
// machine (markDirtyAfter), and every InventoryInterval (default 10
// minutes) when it changed since the last upload.
func (a *Agent) Run(ctx context.Context) error {
	if a.store == nil {
		return errors.New("remote: agent has no store")
	}
	// Package requests (phase F): the agent-start rule, then the report loop
	// until Run returns; a planning goroutine is cancelled when it does.
	if st := a.packagesState(); st != nil && st.store != nil {
		a.packagesAtStart(st)
		rctx, stopReports := context.WithCancel(ctx)
		var reports sync.WaitGroup
		reports.Add(1)
		go func() {
			defer reports.Done()
			a.runPackagesReports(rctx)
		}()
		defer func() {
			stopReports()
			reports.Wait()
			st.stop()
		}()
	}
	backoff := time.Second
	connected := false
	state := func(s string) {
		if a.OnState != nil {
			a.OnState(s)
		}
	}
	interval := a.InventoryInterval
	if interval == 0 {
		interval = 10 * time.Minute
	}
	var invTicker *time.Ticker
	var invC <-chan time.Time
	stopTicker := func() {
		if invTicker != nil {
			invTicker.Stop()
			invTicker = nil
			invC = nil
		}
	}
	defer stopTicker()
	// The local allowances are narrowed to the parent's list on connect and
	// then every ReconcileInterval (only with a binding folder to narrow).
	var recC <-chan time.Time
	if a.BindingDir != "" {
		every := a.ReconcileInterval
		if every <= 0 {
			every = 10 * time.Minute
		}
		rec := time.NewTicker(every)
		defer rec.Stop()
		recC = rec.C
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		var err error
		if !connected {
			// Confirm the credential before the first long-poll so the user
			// sees "connected" (or "revoked") right away.
			start := time.Now()
			var info AgentInfo
			if info, err = a.Ping(ctx); errors.Is(err, ErrRevoked) {
				// A refusal is checked again before it counts; when the
				// second ping passes, its answer is the parent's list the
				// reconcile below narrows the allowances to (the refused
				// ping's info is empty and would drop every one).
				info, err = a.recheckCredential(ctx)
			}
			if err == nil {
				connected = true
				backoff = time.Second
				state("connected")
				a.reconcileAllowances(start, info)
				if st := a.packagesState(); st != nil {
					st.signal() // report what the parent missed
				}
				// A parent refused the config blocks or the dotfiles
				// detail of an earlier connection (rememberOmitted): this
				// one may run a newer envmgr, so they are tried again.
				a.omitConfig.Store(false)
				a.omitDetail.Store(false)
				// Upload full inventory on connect when granted.
				if HasCap(a.b.Caps, CapInventory) {
					a.uploadInventory(ctx, true)
				}
				// Start periodic inventory ticker.
				if HasCap(a.b.Caps, CapInventory) && interval > 0 {
					stopTicker()
					invTicker = time.NewTicker(interval)
					invC = invTicker.C
				}
			}
		}
		if err == nil {
			// Use select to also respond to inventory ticks, dirty signals
			// and the reconcile timer while polling.
			select {
			case <-a.InventoryDirtyCh:
				if HasCap(a.b.Caps, CapInventory) {
					if a.uploadInventory(ctx, true) {
						a.inventoryDirty.Store(false)
					}
				}
				continue
			case <-invC:
				if HasCap(a.b.Caps, CapInventory) {
					a.uploadInventory(ctx, false)
				}
				continue
			case <-recC:
				a.reconcileNow(ctx)
				continue
			default:
			}
			if err = a.once(ctx); err == nil {
				continue
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrRevoked) {
			// Nothing may be approved for a parent that revoked this machine.
			a.packagesCancelOpen(pkgrequest.ReasonRevoked)
			return ErrRevoked
		}
		if errors.Is(err, ErrFingerprintMismatch) {
			return err // never talk to a different certificate
		}
		connected = false
		stopTicker()
		state("disconnected: " + err.Error())
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > a.MaxBackoff {
			backoff = a.MaxBackoff
		}
	}
}

// uploadInventory collects and POSTs the inventory to the hub. When force is
// false and the hash matches the last upload, the upload is skipped. Errors
// are logged but do not break the agent loop. Returns true when the upload
// succeeded (or was intentionally skipped because nothing changed), false on
// failure so callers can preserve dirty flags for retry.
func (a *Agent) uploadInventory(ctx context.Context, force bool) bool {
	if a.store == nil {
		return false
	}
	var detail func(context.Context) *InventoryDotfilesDetail
	if !a.omitDetail.Load() {
		detail = inventoryDetailFor(a.target())
	}
	inv, err := collectInventory(ctx, a.store, a.HostsFile, a.HomeDir, a.b.Caps, detail)
	if err != nil {
		a.log.Printf("inventory collect failed: %v", err)
		return false
	}
	if a.omitConfig.Load() {
		withoutConfig(&inv)
	}
	if !force && inv.Hash == a.lastInventoryHash && a.lastInventoryHash != "" {
		return true // unchanged; not a failure
	}
	_, err = doJSON(ctx, a.http, http.MethodPost, a.url("/v1/agent/inventory"), a.b.Credential, inv, nil)
	// A parent older than phase G decodes strictly and refuses the config
	// blocks (400): send it once more without them. A parent older than
	// phase E then refuses the dotfiles detail too: once more without it. At
	// most two retries. A current parent also answers 400 for other reasons
	// (hosts groups that break the rules, a body it cannot read), so the
	// parts are left out of later uploads only when a retry without them was
	// taken (rememberOmitted).
	droppedConfig, droppedDetail := false, false
	if StatusOf(err) == http.StatusBadRequest && withoutConfig(&inv) {
		droppedConfig = true
		_, err = doJSON(ctx, a.http, http.MethodPost, a.url("/v1/agent/inventory"), a.b.Credential, inv, nil)
	}
	if StatusOf(err) == http.StatusBadRequest && withoutDetail(&inv) {
		droppedDetail = true
		_, err = doJSON(ctx, a.http, http.MethodPost, a.url("/v1/agent/inventory"), a.b.Credential, inv, nil)
	}
	if err == nil {
		a.rememberOmitted(droppedConfig, droppedDetail, "the inventory")
	}
	if StatusOf(err) == http.StatusTooManyRequests {
		// The parent limits uploads; the periodic one sends the state later.
		a.log.Printf("inventory upload deferred: the parent limits how often it takes one")
		return false
	}
	if err != nil {
		a.log.Printf("inventory upload failed: %v", err)
		return false
	}
	a.lastInventoryHash = inv.Hash
	return true
}

// once performs one poll and, if a job arrived, executes it under ctx and
// posts the result (also when ctx ended during the job: postResult). A
// refusal of the credential is checked again before it
// counts as a revocation (confirmRevoked). A result whose post was refused
// while the check passes is posted once more: the job ran here, and the
// parent would otherwise report it (a change this machine applied) as
// unanswered.
func (a *Agent) once(ctx context.Context) error {
	var job Job
	status, err := doJSON(ctx, a.http, http.MethodGet, a.url("/v1/agent/poll"), a.b.Credential, nil, &job)
	if StatusOf(err) == http.StatusUnauthorized {
		return a.confirmRevoked(ctx)
	}
	if err != nil {
		return err
	}
	if status == http.StatusNoContent {
		return nil
	}
	t := a.target()
	if job.Op == OpInventory && a.omitDetail.Load() {
		t.Allowance = nil // no detail is sent, so none is collected
	}
	res := ExecuteJobContext(withDotfilesLog(ctx, a.log), t, job)
	switch {
	case job.IsHosts():
		// Audit trail for hosts edits (security sensitive).
		a.log.Printf("parent=%q op=%s profile=%q group=%q hostnames=%v dryRun=%v ok=%v%s", a.b.Parent, job.Op, job.Args.Profile, job.Args.Group, job.Args.Hostnames, job.Args.DryRun, res.OK, errSuffix(res))
	case job.IsDotfiles():
		// One line per dotfiles job: ids, counts and codes, never a path,
		// an entry name or text the parent sent.
		a.log.Print(dotfilesJobLine(job, res))
	case job.IsPackages():
		// One line per packages job: the op, the request id's prefix, ok, the
		// state and the code; never a name, a path or text.
		a.log.Print(packagesJobLine(job, res))
	case job.IsConfig():
		// One line per config job: the op, the profile, ok, changed and the
		// code; never the server, the app or the env.
		a.log.Print(configJobLine(job, res))
	default:
		a.log.Printf("parent op=%s profile=%q ok=%v", job.Op, job.Args.Profile, res.OK)
	}
	a.markDirtyAfter(job, res)
	if !validJobID(job.ID) {
		return nil
	}
	if job.Op == OpInventory && res.Inventory != nil && a.omitDetail.Load() {
		withoutDetail(res.Inventory)
	}
	if job.Op == OpInventory && res.Inventory != nil && a.omitConfig.Load() {
		withoutConfig(res.Inventory)
	}
	err = a.postResult(ctx, job.ID, res)
	// The older-parent fallback of uploads (at most two retries, the parts
	// left out of later answers only when a retry without them was taken),
	// so a relayed inventory never makes the agent reconnect.
	droppedConfig, droppedDetail := false, false
	if StatusOf(err) == http.StatusBadRequest && job.Op == OpInventory && res.Inventory != nil && withoutConfig(res.Inventory) {
		droppedConfig = true
		err = a.postResult(ctx, job.ID, res)
	}
	if StatusOf(err) == http.StatusBadRequest && job.Op == OpInventory && res.Inventory != nil && withoutDetail(res.Inventory) {
		droppedDetail = true
		err = a.postResult(ctx, job.ID, res)
	}
	if err == nil {
		a.rememberOmitted(droppedConfig, droppedDetail, "an inventory answer")
	}
	if StatusOf(err) == http.StatusUnauthorized {
		// The parent refused the post before it looked at the answer.
		if err := a.confirmRevoked(ctx); err != nil {
			return err
		}
		// The refusal was a mistake of a moment: post the answer once more.
		if err = a.postResult(ctx, job.ID, res); StatusOf(err) == http.StatusUnauthorized {
			if err := a.confirmRevoked(ctx); err != nil {
				return err
			}
			a.log.Printf("parent op=%s: the parent refused its answer twice; dropped", job.Op)
			return nil
		}
	}
	if StatusOf(err) == http.StatusNotFound {
		return nil // parent stopped waiting
	}
	return err
}

// rememberOmitted leaves the config blocks (config) and the dotfiles detail
// (detail) out of later uploads and inventory answers, after a post of what
// (the inventory or an inventory answer) was taken only without them: the
// parent runs an envmgr older than phase G (or E). It is called only when the
// retry without them succeeded, which proves they caused the 400; a 400 the
// retry gets as well (a current parent refusing for another reason) changes
// nothing, and the next post carries them again. The marks hold until the
// agent reconnects (Run clears them), so a parent updated in between gets
// them again.
func (a *Agent) rememberOmitted(config, detail bool, what string) {
	if config && !a.omitConfig.Swap(true) {
		a.log.Printf("the parent refused the config-server blocks of %s (an older envmgr); sending it without until this agent reconnects", what)
	}
	if detail && !a.omitDetail.Swap(true) {
		a.log.Printf("the parent refused the dotfiles detail of %s (an older envmgr); sending it without until this agent reconnects", what)
	}
}

// resultPostTimeout is how long the post of a job's answer may still take
// once the loop's context has ended (a var for tests).
var resultPostTimeout = 5 * time.Second

// postResult posts res as the answer to job id. The post does not end with
// ctx: when `agent run` stops during a job (a stop signal cancels the loop's
// context), the job ends part-way and its answer still reaches the parent,
// which would otherwise wait out its run timeout knowing nothing of what was
// applied (a stopped link's entries). From the moment ctx ends the post has
// resultPostTimeout left, so a stop never waits long; until then it has the
// HTTP client's own bound (60 s), as every other call to the parent, so a
// large answer on a slow uplink or a parent slow to take it is not cut short.
func (a *Agent) postResult(ctx context.Context, id string, res Result) error {
	post, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		t := time.AfterFunc(resultPostTimeout, cancel)
		context.AfterFunc(post, func() { t.Stop() })
	})
	defer stop()
	_, err := doJSON(post, a.http, http.MethodPost, a.url("/v1/agent/result/"+id), a.b.Credential, res, nil)
	return err
}

// markDirtyAfter marks the inventory dirty after a job that changed this
// machine (resultChangedChild: a successful put, set, unset, delete or hosts
// edit, not a dry run; a dotfiles pull, link or unlink that changed
// something, also one the deadline stopped, and a pull whose state after git
// could not be read; never a dotfiles status, plan or dry run), so the hub's
// copy, which the panel shows, follows soon. The upload itself goes through
// the usual dirty signal: the loop sends it before its next poll, and
// signals of several jobs collapse into one upload. Nothing is marked
// without the inventory grant (no upload would be sent).
func (a *Agent) markDirtyAfter(job Job, res Result) {
	if resultChangedChild(job, res) && HasCap(a.b.Caps, CapInventory) {
		a.MarkInventoryDirty()
	}
}

// withoutConfig removes the config block of every profile of inv (and sets
// its hash again); it reports whether there was one. It mirrors
// withoutDetail.
func withoutConfig(inv *InventoryResult) bool {
	if inv == nil {
		return false
	}
	had := false
	for i := range inv.Profiles {
		if inv.Profiles[i].Config != nil || inv.Profiles[i].ConfigInvalid {
			inv.Profiles[i].Config = nil
			inv.Profiles[i].ConfigInvalid = false
			had = true
		}
	}
	if had {
		inv.Hash = computeInventoryHash(*inv)
	}
	return had
}

func errSuffix(res Result) string {
	if res.OK || res.Error == "" {
		return ""
	}
	return fmt.Sprintf(" error=%q", res.Error)
}

func validJobID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
