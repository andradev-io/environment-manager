package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const adminFile = "admin.json"

// ErrHubNotRunning means no running `envmgr parent serve` was found.
var ErrHubNotRunning = errors.New("the parent hub is not running (start it with `envmgr parent serve`)")

// AdminInfo is written to <parent dir>/admin.json (0600) by a running hub so
// the local parent CLI can reach its loopback admin API. The admin token is
// regenerated on every start and the file is removed on clean shutdown.
type AdminInfo struct {
	Addr        string `json:"addr"`              // loopback admin listener
	Token       string `json:"token"`             // admin bearer token (local admin only)
	Fingerprint string `json:"fingerprint"`       // hub certificate, pinned by the CLI
	PublicAddr  string `json:"publicAddr"`        // the address new invites carry: --addr-public, else the listen address
	WebAddr     string `json:"webAddr,omitempty"` // web panel listener; empty when off
	PID         int    `json:"pid"`
}

// WebConfig configures the optional web listener started alongside the hub.
// It lives here (not in internal/web) so StartHub can accept it without an
// import cycle.
type WebConfig struct {
	Enabled  bool
	Addr     string // e.g. "127.0.0.1:7780"
	CertFile string // optional; when empty, reuse hub identity cert
	KeyFile  string // required when CertFile is set
	// Setup offers the first-run admin setup page while no admin exists
	// (phase G, G4); false with `parent serve --no-setup`.
	Setup bool
	// Proxies, when set, makes the listener speak plain HTTP and answer only
	// these addresses: a reverse proxy ends TLS in front of it (`parent serve
	// --web-behind-proxy`). No certificate is used then.
	Proxies []netip.Prefix
}

// ReadAdminInfo reads admin.json from dir.
func ReadAdminInfo(dir string) (*AdminInfo, error) {
	b, err := os.ReadFile(filepath.Join(dir, adminFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrHubNotRunning
	}
	if err != nil {
		return nil, err
	}
	var ai AdminInfo
	if err := json.Unmarshal(b, &ai); err != nil {
		return nil, fmt.Errorf("%s: %w", adminFile, err)
	}
	return &ai, nil
}

// RunningHub is a started hub: public TLS listener, loopback admin listener,
// and optional web listener for the admin panel.
type RunningHub struct {
	Hub         *Hub
	Identity    *Identity
	PublicAddr  string
	AdminAddr   string
	WebAddr     string // empty when web listener is off
	adminToken  string
	dir         string
	public      *http.Server
	admin       *http.Server
	web         *http.Server
	webHandle   *WebServerHandle
	handling    *inflight // the public and admin listeners' requests
	publicErr   chan error
	adminClosed chan error
	webClosed   chan error
}

// StartHub loads/creates the identity in cfg.State's dir, listens on addr
// (public, TLS) and on 127.0.0.1:0 (admin, TLS, loopback only), and optionally
// starts a web listener for the admin panel. When webCfg.Enabled is true the
// web listener binds to webCfg.Addr using webCfg.CertFile/KeyFile (or the hub
// identity cert when those are empty). Call Close to stop all listeners and
// remove admin.json.
func StartHub(cfg HubConfig, addr string, webCfg WebConfig) (*RunningHub, error) {
	if cfg.State == nil {
		return nil, errors.New("remote: nil hub state")
	}
	dir := cfg.State.Dir()
	id, err := LoadOrCreateIdentity(dir)
	if err != nil {
		return nil, err
	}
	hub, err := NewHub(cfg)
	if err != nil {
		return nil, err
	}
	token, err := generateSecret()
	if err != nil {
		return nil, err
	}
	pubLn, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	admLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		pubLn.Close()
		return nil, err
	}
	handling := newInflight()
	rh := &RunningHub{
		Hub: hub, Identity: id, dir: dir, adminToken: token,
		PublicAddr: pubLn.Addr().String(), AdminAddr: admLn.Addr().String(),
		public:      newTLSServer(handling.wrap(hub.PublicHandler()), id.Cert),
		admin:       newTLSServer(handling.wrap(hub.AdminHandler(token)), id.Cert),
		handling:    handling,
		publicErr:   make(chan error, 1),
		adminClosed: make(chan error, 1),
		webClosed:   make(chan error, 1),
	}
	inviteAddr := cfg.InviteAddr
	if inviteAddr == "" {
		inviteAddr = rh.PublicAddr
	}
	// Before the web listener starts: its invite endpoints read it.
	hub.SetInviteTarget(inviteAddr, id.Fingerprint)
	info := AdminInfo{Addr: rh.AdminAddr, Token: token, Fingerprint: id.Fingerprint, PublicAddr: inviteAddr, PID: os.Getpid()}
	if webCfg.Enabled {
		ws, err := startWebListener(webCfg, hub, id, cfg.Logger)
		if err != nil {
			pubLn.Close()
			admLn.Close()
			return nil, err
		}
		rh.web = ws.Server
		rh.webHandle = ws
		rh.WebAddr = ws.Addr()
		info.WebAddr = rh.WebAddr
	}
	if err := writeJSONFile(filepath.Join(dir, adminFile), info); err != nil {
		pubLn.Close()
		admLn.Close()
		// The web listener already serves: close it too, so a hub that
		// failed to start leaves nothing listening.
		rh.stopWebListener()
		return nil, err
	}
	// No relay survives a restart: a package request the hub was relaying is
	// unconfirmed until its machine reports (section 3, "Hub start"). Only
	// once every listener is bound and admin.json is written: a second serve
	// on the same home that fails to start (another hub holds the address,
	// admin.json cannot be written) changes nothing of the requests.
	if err := cfg.State.packagesHubStart(); err != nil {
		hub.log.Printf("package requests: the mirror (%s) could not be read or written, so the requests in relay are not marked unconfirmed", packagesMirrorFile)
	}
	go func() { rh.publicErr <- rh.public.ServeTLS(pubLn, "", "") }()
	go func() { rh.adminClosed <- rh.admin.ServeTLS(admLn, "", "") }()
	return rh, nil
}

// stopWebListener closes the web listener of a hub that did not start, at
// once (its connections too) and with the resources its Stop releases. It
// does nothing when the web listener is not enabled.
func (rh *RunningHub) stopWebListener() {
	if rh.webHandle != nil && rh.webHandle.Stop != nil {
		rh.webHandle.Stop()
	}
	if rh.web != nil {
		_ = rh.web.Close()
	}
}

// Done returns a channel that receives the public listener's terminal error.
func (rh *RunningHub) Done() <-chan error { return rh.publicErr }

// Close shuts all listeners down and removes admin.json.
// Long-polls and in-flight relays are cut immediately (children reconnect).
// The hub's pending offline checks and trailing inventory events are
// stopped first, so nothing is emitted after the hub went down. It then waits
// for the child and admin requests still being handled, at most
// closeHandlersWait. A request that outlasts it, or a panel request that
// outlasts the web listener's Shutdown, can still write to the parent folder.
func (rh *RunningHub) Close() error {
	rh.Hub.stopTimers()
	// Remove admin.json only if it is still ours (another hub may have replaced it).
	if ai, err := ReadAdminInfo(rh.dir); err == nil && ai.Token == rh.adminToken {
		_ = os.Remove(filepath.Join(rh.dir, adminFile))
	}
	if rh.webHandle != nil && rh.webHandle.Stop != nil {
		rh.webHandle.Stop()
	}
	if rh.web != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = rh.web.Shutdown(ctx)
	}
	_ = rh.admin.Close()
	err := rh.public.Close()
	rh.handling.stop(closeHandlersWait)
	return err
}

// startWebListener starts the admin panel HTTPS listener. It imports internal/web
// lazily through a function variable so tests can stub it; production code sets
// it in init(). The handler receives the hub, a fresh session manager, a creds
// loader pointed at dir, and the parent dir for recovery code consumption.
var startWebListener = defaultStartWebListener

func defaultStartWebListener(cfg WebConfig, hub *Hub, id *Identity, logger *log.Logger) (*WebServerHandle, error) {
	// This indirection exists because internal/web imports internal/remote,
	// so we cannot import internal/web here directly. The real implementation
	// is wired in internal/web/server.go's init-time registration via
	// RegisterWebStarter. When no starter is registered (e.g. tests that do
	// not import internal/web), we return an error.
	if webStarterFunc == nil {
		return nil, errors.New("web listener requested but internal/web package not loaded")
	}
	return webStarterFunc(cfg, hub, id, logger)
}

// WebServerHandle is the minimal interface StartHub needs from the web server.
// Exported so internal/web can construct it via RegisterWebStarter.
type WebServerHandle struct {
	Server *http.Server
	Addr_  string
	// Stop, when set, releases resources tied to the listener that outlive
	// Shutdown (e.g. the admin session cleanup goroutine).
	Stop func()
	// Setup is the web listener's first-run setup state (phase G, G4); nil
	// when the starter made none.
	Setup SetupHandle
}

// Addr returns the resolved listen address.
func (h *WebServerHandle) Addr() string { return h.Addr_ }

// webStarterFunc is set by internal/web.RegisterWebStarter at init time.
var webStarterFunc func(cfg WebConfig, hub *Hub, id *Identity, logger *log.Logger) (*WebServerHandle, error)

// RegisterWebStarter is called by internal/web's init to wire the real web
// listener factory without an import cycle.
func RegisterWebStarter(fn func(cfg WebConfig, hub *Hub, id *Identity, logger *log.Logger) (*WebServerHandle, error)) {
	webStarterFunc = fn
}

func webStarter(cfg WebConfig, hub *Hub, id *Identity, logger *log.Logger) (*WebServerHandle, error) {
	if webStarterFunc == nil {
		return nil, errors.New("web listener requested but internal/web package not loaded")
	}
	return webStarterFunc(cfg, hub, id, logger)
}

// AdminClient talks to a running hub's loopback admin API.
type AdminClient struct {
	info *AdminInfo
	http *http.Client
}

// NewAdminClient reads admin.json in dir and returns a pinned admin client.
func NewAdminClient(dir string) (*AdminClient, error) {
	ai, err := ReadAdminInfo(dir)
	if err != nil {
		return nil, err
	}
	if !IsLoopbackAddr(ai.Addr) {
		return nil, fmt.Errorf("%s: admin address %q is not loopback", adminFile, ai.Addr)
	}
	c, err := pinnedClient(ai.Fingerprint, 30*time.Second)
	if err != nil {
		return nil, err
	}
	return &AdminClient{info: ai, http: c}, nil
}

// Info returns the hub's admin.json contents.
func (a *AdminClient) Info() AdminInfo { return *a.info }

func (a *AdminClient) do(method, path string, in, out any) error {
	_, err := doJSON(context.Background(), a.http, method, "https://"+a.info.Addr+path, a.info.Token, in, out)
	var ne *net.OpError
	if errors.As(err, &ne) && (errors.Is(err, syscall.ECONNREFUSED) || ne.Op == "dial") {
		return ErrHubNotRunning
	}
	return err
}

// Agents lists enrolled agents with online state.
func (a *AdminClient) Agents() ([]AgentStatus, error) {
	var out []AgentStatus
	return out, a.do(http.MethodGet, "/admin/v1/agents", nil, &out)
}

// Relay runs job on agent through the hub. A Result with OK=false carries the
// child's error message.
func (a *AdminClient) Relay(agent string, job Job) (Result, error) {
	var res Result
	err := a.do(http.MethodPost, "/admin/v1/relay", relayRequest{Agent: agent, Job: job}, &res)
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.Message != "" {
			return Result{}, errors.New(ae.Message)
		}
		return Result{}, err
	}
	return res, nil
}

// Inventory returns the stored inventory result for an agent from the hub's
// admin API. A 404 means no inventory has been collected yet. The name is
// one escaped path segment (url.PathEscape), so a '?', '#' or '/' in it
// never makes the hub read another agent's copy.
func (a *AdminClient) Inventory(agent string) (InventoryResult, error) {
	var out InventoryResult
	err := a.do(http.MethodGet, "/admin/v1/inventory/"+url.PathEscape(agent), nil, &out)
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			return InventoryResult{}, fmt.Errorf("no inventory for agent %q", agent)
		}
		return InventoryResult{}, err
	}
	return out, nil
}

// CreateJoinCode stores a single-use invite in st and returns the join code
// for a child (publicAddr must be reachable from the child).
// caps are extra grants recorded with the invite (ValidCaps).
func CreateJoinCode(st *HubState, fingerprint, publicAddr, name string, role Role, ttl time.Duration, caps ...string) (string, Invite, error) {
	if err := ValidAddress(publicAddr); err != nil {
		return "", Invite{}, err
	}
	fp, err := NormalizeFingerprint(fingerprint)
	if err != nil {
		return "", Invite{}, err
	}
	secret, inv, err := st.CreateInvite(name, role, ttl, caps...)
	if err != nil {
		return "", Invite{}, err
	}
	jc := JoinCode{Addr: publicAddr, FP: fp, Secret: secret, Exp: inv.ExpiresAt.Unix()}
	if inv.NameFixed {
		jc.Name = inv.Name
	}
	return jc.Encode(), inv, nil
}

// NewHubLogger returns a logger with the hub prefix.
func NewHubLogger(w interface{ Write([]byte) (int, error) }) *log.Logger {
	return log.New(w, "envmgr parent: ", log.LstdFlags)
}
