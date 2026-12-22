package config

import (
	stdcontext "context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/internal/resolve"
	"github.com/spf13/cobra"
)

// Key sources reported by `config status` (stable: they appear in --json).
const (
	KeyStored      = "stored"       // the OS credential store (app/env or server-wide)
	KeyEnv         = "env"          // $ENVMGR_CONFIG_API_KEY, the server is trusted
	KeyEnvWithheld = "env-withheld" // $ENVMGR_CONFIG_API_KEY is set, the server is not trusted, nothing stored
	KeyNone        = "none"         // no key at all
	KeyError       = "error"        // the lookup failed (store unreadable, timed out)
	// KeyNotLookedUp: a source your parent set that is not accepted, or whose
	// server breaks the attach rule; no key is looked up for it.
	KeyNotLookedUp = "not-looked-up"
)

// Cache states reported by `config status`.
const (
	CachePresent = "present"
	CacheAbsent  = "absent"
	CacheUnknown = "unknown"
)

// keyLookupTimeout bounds the credential-store lookup of one profile (a
// locked store may wait for an unlock dialog).
const keyLookupTimeout = 5 * time.Second

// maxSkippedShown caps the skipped names printed in the text report (--json
// lists them all).
const maxSkippedShown = 20

// findScopedKey looks up the API key of a source the person set, and
// findAppKey the key of a source a parent set (exactly its account); tests
// replace them. They go through the resolver, so `config status` applies
// the same rules as an activation.
var (
	findScopedKey = configsrc.FindKeyScopedContext
	findAppKey    = configsrc.FindAppKeyContext
)

// CacheState is what `config status` knows about a profile's offline cache.
type CacheState struct {
	State     string    // CachePresent, CacheAbsent or CacheUnknown
	FetchedAt time.Time // when the cached copy was fetched (CachePresent only)
}

// statCache is the single seam for the cache report. It defaults to what
// configsrc exports today (Cache.Get, whose values are dropped at once); the
// cache Stat function can replace it. Returning CacheUnknown prints
// "cache: unknown".
var statCache = func(c configsrc.Cache, server, app, env string) CacheState {
	ok, at, _, _ := c.Stat(server, app, env, time.Now())
	if !ok {
		return CacheState{State: CacheAbsent}
	}
	return CacheState{State: CachePresent, FetchedAt: at}
}

// now is the clock of the cache age (tests replace it).
var now = time.Now

// statusReport is the --json document. Every key is always present (except
// setByParent and parentValuesAccepted, present only for a source your
// parent set); values that are not known are null. It never holds a
// variable value or a key.
type statusReport struct {
	OK       bool            `json:"ok"`
	Profiles []profileStatus `json:"profiles"`
}

type profileStatus struct {
	Profile        string      `json:"profile"`
	OK             bool        `json:"ok"`
	Server         string      `json:"server"`
	App            string      `json:"app"`
	Env            string      `json:"env"`
	ServerTrusted  bool        `json:"serverTrusted"`
	KeySource      string      `json:"keySource"`
	EnvKeyWithheld bool        `json:"envKeyWithheld"`
	Requested      bool        `json:"requested"`
	Reachable      bool        `json:"reachable"`
	HTTPStatus     int         `json:"httpStatus"`
	KeyAccepted    *bool       `json:"keyAccepted"`
	Variables      *int        `json:"variables"`
	Skipped        []string    `json:"skipped"`
	Cache          cacheReport `json:"cache"`
	Problems       []string    `json:"problems"`
	// SetByParent: the source was set by this machine's parent (admin
	// panel); it uses only a key stored for exactly its app/env, and only
	// once ParentAccepted.
	SetByParent    bool  `json:"setByParent,omitempty"`
	ParentAccepted *bool `json:"parentValuesAccepted,omitempty"`
}

type cacheReport struct {
	State      string  `json:"state"`
	FetchedAt  *string `json:"fetchedAt"`
	AgeSeconds *int64  `json:"ageSeconds"`
}

func (c *commandDefinition) status(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	store, err := c.deps.store()
	if err != nil {
		return err
	}
	names := args
	if len(names) == 0 {
		if names, err = store.List(); err != nil {
			return err
		}
	}
	report := statusReport{OK: true, Profiles: []profileStatus{}}
	for _, name := range names {
		p, err := store.Get(name)
		switch {
		case errors.Is(err, profile.ErrNotFound):
			if len(args) == 0 {
				continue // removed while listing
			}
			report.add(failed(name, fmt.Sprintf("profile %q not found", name)))
			continue
		case err != nil:
			report.add(failed(name, err.Error()))
			continue
		case p.Source == nil:
			if len(args) > 0 {
				report.add(failed(name, fmt.Sprintf("profile %q has no config-server source (envmgr profile add %s --from-config <app>/<env>)", name, name)))
			}
			continue
		}
		report.add(checkProfile(cmd.Context(), store, p))
	}
	out := cmd.OutOrStdout()
	if c.statusJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return err
		}
	} else {
		if len(report.Profiles) == 0 {
			fmt.Fprintln(cmd.ErrOrStderr(), "envmgr: no profile has a config-server source")
		}
		writeText(out, report)
	}
	if !report.OK {
		// The report already says what is wrong: exit 1 without another line.
		return exitcode.New(exitcode.Failed, nil)
	}
	return nil
}

func (r *statusReport) add(p profileStatus) {
	r.Profiles = append(r.Profiles, p)
	r.OK = r.OK && p.OK
}

func failed(name, problem string) profileStatus {
	return profileStatus{Profile: name, Skipped: []string{}, Cache: cacheReport{State: CacheUnknown}, Problems: []string{problem}}
}

// checkProfile looks up the key of p's source, makes one request to the
// server (never when there is no key to send) and reads the cache state. The
// key lookup is the activation's (resolve.Resolver.LookupKey: the
// trusted-server rule, and for a source a parent set the acceptance and the
// exact-account gate), and the key state and the result are recorded in the
// status files the admin panel reads, as an activation records them. The
// offline cache is not updated here.
func checkProfile(ctx stdcontext.Context, store *profile.Store, p profile.Profile) profileStatus {
	src := *p.Source
	st := profileStatus{
		Profile:       p.Name,
		Server:        src.Server,
		App:           src.App,
		Env:           src.Env,
		ServerTrusted: serverTrusted(src.Server) && !p.SourceFromParent,
		Skipped:       []string{},
		Problems:      []string{},
	}
	if p.SourceFromParent {
		st.SetByParent = true
		st.ParentAccepted = boolPtr(!p.RemoteWritten)
	}
	st.Cache = cacheOf(statCache(configsrc.Cache{Dir: store.Dir}, src.Server, src.App, src.Env))

	r := resolve.ForStore(store, nil)
	r.KeyScopedContext = findScopedKey
	r.AppKeyContext = findAppKey
	key, ok := st.lookupKey(ctx, r, p)
	if ok {
		st.fetch(ctx, r, src, key)
	}
	st.OK = len(st.Problems) == 0
	return st
}

// lookupKey fills the key fields; ok is false when there is no key to send.
func (st *profileStatus) lookupKey(ctx stdcontext.Context, r *resolve.Resolver, p profile.Profile) (string, bool) {
	envSet := strings.TrimSpace(os.Getenv(configsrc.EnvAPIKey)) != ""
	kctx, cancel := stdcontext.WithTimeout(ctx, keyLookupTimeout)
	defer cancel()
	k, err := r.LookupKey(kctx, p)
	problem := func() {
		st.Problems = append(st.Problems, strings.TrimPrefix(err.Error(), fmt.Sprintf("profile %q: ", p.Name)))
	}
	switch {
	case err == nil && k.Scope == configsrc.ScopeEnv:
		st.KeySource = KeyEnv
		return k.Key, true
	case err == nil:
		st.KeySource = KeyStored
		st.EnvKeyWithheld = envSet && !st.ServerTrusted
		return k.Key, true
	case errors.Is(err, resolve.ErrNotAccepted), errors.Is(err, resolve.ErrParentServer):
		st.KeySource = KeyNotLookedUp
		st.EnvKeyWithheld = envSet
		problem()
	case errors.Is(err, configsrc.ErrEnvKeyUntrusted):
		st.KeySource, st.EnvKeyWithheld = KeyEnvWithheld, true
		problem()
	case errors.Is(err, configsrc.ErrNoKey):
		st.KeySource = KeyNone
		st.EnvKeyWithheld = envSet && p.SourceFromParent
		if p.SourceFromParent {
			problem()
			break
		}
		src := *p.Source
		st.Problems = append(st.Problems, fmt.Sprintf("no API key for %s/%s on %s; run \"envmgr config login --profile %s\" (or set $%s and $%s)",
			src.App, src.Env, prompt.Printable(src.Server), p.Name, configsrc.EnvAPIKey, configsrc.EnvServer))
	default:
		st.KeySource = KeyError
		problem()
	}
	return "", false
}

// fetch makes the one request, fills the server fields and records the
// result. Fetch redacts the key from every error and skipped name it
// returns. The transport is configsrc's own for the server (for plain http:
// no proxy, loopback addresses only), wrapped to see the HTTP status.
func (st *profileStatus) fetch(ctx stdcontext.Context, r *resolve.Resolver, src profile.Source, key string) {
	rec := &statusRecorder{base: configsrc.TransportFor(src.Server)}
	client := &configsrc.Client{HTTP: &http.Client{
		Timeout:   requestTimeout(),
		Transport: rec,
		// Never follow redirects, as configsrc does: the key goes to the configured host only.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	st.Requested = true
	res, err := client.Fetch(ctx, src.Server, src.App, src.Env, key)
	r.RecordFetch(src, err)
	st.HTTPStatus = rec.status
	st.Reachable = rec.status != 0
	if err == nil {
		st.KeyAccepted = boolPtr(true)
		n := len(res.Vars)
		st.Variables = &n
		st.Skipped = append(st.Skipped, res.Skipped...)
		return
	}
	if errors.Is(err, configsrc.ErrAuth) || errors.Is(err, configsrc.ErrNotFound) {
		st.KeyAccepted = boolPtr(false)
	}
	st.Problems = append(st.Problems, err.Error())
}

// statusRecorder remembers the HTTP status of the response (0 when none came).
type statusRecorder struct {
	base   http.RoundTripper
	status int
}

func (r *statusRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.base.RoundTrip(req)
	if resp != nil {
		r.status = resp.StatusCode
	}
	return resp, err
}

// requestTimeout is the request timeout configsrc uses:
// $ENVMGR_CONFIG_TIMEOUT when it is a positive duration, else the default.
func requestTimeout() time.Duration {
	if d, err := time.ParseDuration(os.Getenv(configsrc.EnvTimeout)); err == nil && d > 0 {
		return d
	}
	return configsrc.DefaultTimeout
}

// serverTrusted reports whether $ENVMGR_CONFIG_API_KEY may be sent to server:
// it is $ENVMGR_CONFIG_URL or listed in $ENVMGR_CONFIG_TRUSTED_SERVERS. The
// same rule as configsrc's own (envKeyFor), which decides what is sent.
func serverTrusted(server string) bool {
	want, err := configsrc.NormalizeServer(server)
	if err != nil {
		return false
	}
	candidates := append([]string{os.Getenv(configsrc.EnvServer)}, strings.Split(os.Getenv(configsrc.EnvTrustedServers), ",")...)
	for _, c := range candidates {
		if c = strings.TrimSpace(c); c == "" {
			continue
		}
		if got, err := configsrc.NormalizeServer(c); err == nil && strings.EqualFold(got, want) {
			return true
		}
	}
	return false
}

func cacheOf(cs CacheState) cacheReport {
	out := cacheReport{State: cs.State}
	switch cs.State {
	case CachePresent:
		at := cs.FetchedAt.UTC().Format(time.RFC3339)
		age := int64(now().Sub(cs.FetchedAt) / time.Second)
		out.FetchedAt, out.AgeSeconds = &at, &age
	case CacheAbsent:
	default:
		out.State = CacheUnknown
	}
	return out
}

func boolPtr(b bool) *bool { return &b }

// writeText prints the human report. Server-controlled text (skipped names)
// is quoted, so it cannot drive the terminal.
func writeText(w io.Writer, r statusReport) {
	for i, p := range r.Profiles {
		if i > 0 {
			fmt.Fprintln(w)
		}
		if p.Server == "" {
			fmt.Fprintf(w, "profile %s\n", p.Profile)
		} else {
			fmt.Fprintf(w, "profile %s (%s/%s on %s)\n", p.Profile, p.App, p.Env, prompt.Printable(p.Server))
			if p.SetByParent {
				fmt.Fprintf(w, "  set by:     %s\n", describeParent(p))
			}
			fmt.Fprintf(w, "  key:        %s\n", describeKey(p))
			switch {
			case p.SetByParent:
				fmt.Fprintf(w, "  trusted:    never ($%s is not used for a source your parent set)\n", configsrc.EnvAPIKey)
			default:
				fmt.Fprintf(w, "  trusted:    %s\n", yesNo(p.ServerTrusted, "yes ($"+configsrc.EnvAPIKey+" may be sent here)", "no ($"+configsrc.EnvAPIKey+" is not sent here)"))
			}
			fmt.Fprintf(w, "  server:     %s\n", describeServer(p))
			if p.KeyAccepted != nil {
				fmt.Fprintf(w, "  accepted:   %s\n", yesNo(*p.KeyAccepted, "yes", "no"))
			}
			if p.Variables != nil {
				fmt.Fprintf(w, "  variables:  %d\n", *p.Variables)
			}
			if len(p.Skipped) > 0 {
				fmt.Fprintf(w, "  skipped:    %s\n", quotedNames(p.Skipped))
			}
			fmt.Fprintf(w, "  cache:      %s\n", describeCache(p.Cache))
		}
		if p.OK {
			fmt.Fprintln(w, "  status:     OK")
			continue
		}
		for _, problem := range p.Problems {
			fmt.Fprintf(w, "  problem:    %s\n", problem)
		}
	}
}

// describeParent is the "set by" line of a source your parent set.
func describeParent(p profileStatus) string {
	if p.ParentAccepted != nil && *p.ParentAccepted {
		return "your parent (accepted)"
	}
	return "your parent (not accepted: run `envmgr config accept " + p.Profile + "`)"
}

func describeKey(p profileStatus) string {
	switch {
	case p.SetByParent && p.KeySource == KeyStored:
		return "OS credential store (the key stored for exactly " + p.App + "/" + p.Env + ")"
	case p.SetByParent && p.KeySource == KeyNone:
		return "none stored for exactly " + p.App + "/" + p.Env + " (a source your parent set uses no other key)"
	case p.KeySource == KeyNotLookedUp:
		return "not looked up"
	}
	switch p.KeySource {
	case KeyStored:
		if p.EnvKeyWithheld {
			return "OS credential store ($" + configsrc.EnvAPIKey + " withheld: server not trusted)"
		}
		return "OS credential store"
	case KeyEnv:
		return "$" + configsrc.EnvAPIKey + " (trusted server)"
	case KeyEnvWithheld:
		return "none sent: $" + configsrc.EnvAPIKey + " withheld (server not trusted) and nothing stored"
	case KeyNone:
		return "none"
	}
	return "lookup failed"
}

func describeServer(p profileStatus) string {
	switch {
	case !p.Requested:
		return "not contacted (no key to send)"
	case !p.Reachable:
		return "unreachable"
	}
	return "reachable (HTTP " + strconv.Itoa(p.HTTPStatus) + ")"
}

func describeCache(c cacheReport) string {
	switch c.State {
	case CachePresent:
		at, _ := time.Parse(time.RFC3339, *c.FetchedAt)
		return fmt.Sprintf("present, fetched %s (%s ago)", at.Local().Format("2006-01-02 15:04"), (time.Duration(*c.AgeSeconds) * time.Second).String())
	case CacheAbsent:
		return "none"
	}
	return "unknown"
}

func quotedNames(names []string) string {
	shown := names
	if len(shown) > maxSkippedShown {
		shown = shown[:maxSkippedShown]
	}
	q := make([]string, len(shown))
	for i, n := range shown {
		q[i] = strconv.Quote(n)
	}
	s := strings.Join(q, ", ")
	if more := len(names) - len(shown); more > 0 {
		s += fmt.Sprintf(" and %d more", more)
	}
	return s
}

func yesNo(b bool, yes, no string) string {
	if b {
		return yes
	}
	return no
}
