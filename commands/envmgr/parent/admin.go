package parent

import (
	stdctx "context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/prompt"
	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/webhooks"
	envctx "github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// createAdminCommand builds `envmgr parent admin` (init) and attaches it.
func createAdminCommand(_ *envctx.EnvContext, parent *cobra.Command) *cobra.Command {
	command := newGroup(parent, "admin", "Manage admin panel credentials")
	createAdminInitCommand(command)
	return command
}

// usernameTries is how many answers the username question takes before
// admin init gives up.
const usernameTries = 3

// Fixed texts of admin init (phase G, sections 2.3 and 15.11).
const (
	adminRaceText     = "an admin was created while you typed (by the setup page or another admin init); nothing was written"
	hubRunningNote    = "A hub is running; its setup page closes when the admin is written."
	keepUnreadText    = "admin-creds.json could not be read, so a new admin id was made; existing API tokens no longer work (their records are kept; revoke them or make new ones)"
	cleanupFailedText = "the new admin is written and the earlier admin's tokens no longer work, but cleaning up failed: %v; %s token records and %s subscriptions remain; run the command again or remove them with envmgr parent token revoke / envmgr parent webhook remove"
)

// adminInitIO is what admin init reads from the person: whether stdin is a
// terminal, a line (the username), a hidden secret (the password) and the
// hostname for the TOTP label. Tests replace newAdminInitIO.
type adminInitIO struct {
	terminal   bool
	readLine   func(ctx stdctx.Context, text string) (string, error)
	readSecret func(ctx stdctx.Context, text string) (string, error)
	hostname   func() (string, error)
}

// newAdminInitIO reads from the process's stdin and writes questions to
// stderr.
var newAdminInitIO = func(stderr io.Writer) adminInitIO {
	reader := prompt.NewReader(os.Stdin)
	sr := prompt.NewSecretReader(reader, stderr)
	return adminInitIO{
		terminal: prompt.IsTerminal(os.Stdin),
		readLine: func(ctx stdctx.Context, text string) (string, error) {
			fmt.Fprint(stderr, text)
			return reader.ReadLine(ctx)
		},
		readSecret: sr.ReadSecret,
		hostname:   os.Hostname,
	}
}

// adminInitOptions are admin init's flags.
type adminInitOptions struct {
	force    bool
	keep     bool
	username string
}

func createAdminInitCommand(parent *cobra.Command) {
	var o adminInitOptions
	command := newLeaf(parent, "init", "Initialize admin panel credentials (username, password, TOTP, recovery codes)", 0,
		func(cmd *cobra.Command, args []string) error {
			o.username = ""
			if cmd.Flags().Changed("username") {
				v, _ := cmd.Flags().GetString("username")
				if err := admin.ValidateUsername(v); err != nil {
					return err
				}
				o.username = v
			}
			return runAdminInit(cmd, o)
		})
	f := command.Flags()
	f.BoolVar(&o.force, "force", false, "replace existing credentials with a new admin (the hub must be stopped); revokes the earlier admin's API tokens and removes every webhook subscription")
	f.BoolVar(&o.keep, "keep-tokens-and-webhooks", false, "with --force: keep the admin id, the API tokens and the webhook subscriptions (a forgotten-password reset; never after a hijack)")
	f.String("username", "", "admin username (asked on a terminal; default "+admin.DefaultUsername+")")
}

func runAdminInit(cmd *cobra.Command, o adminInitOptions) error {
	stderr := cmd.ErrOrStderr()
	if o.keep && !o.force {
		return errors.New("--keep-tokens-and-webhooks needs --force")
	}
	st, err := hubState()
	if err != nil {
		return err
	}
	dir := st.Dir()
	hubPID := runningHubPID(dir)
	present := admin.CredsPresent(dir)
	if present && !o.force {
		return fmt.Errorf("admin credentials already exist at %s; use --force to replace them (stop the hub first)", dir)
	}
	if o.force && hubPID != 0 {
		return fmt.Errorf("a hub is running (pid %d); stop it before replacing admin credentials", hubPID)
	}
	if hubPID != 0 {
		// No admin exists: the new file carries a new admin id, so nothing
		// an earlier admin left in the running hub works with it, and the
		// hub's setup page closes when it sees the file.
		fmt.Fprintln(stderr, hubRunningNote)
	}
	in := newAdminInitIO(stderr)
	ctx := cmd.Context()
	if ctx == nil {
		ctx = stdctx.Background()
	}
	username, err := adminUsername(ctx, stderr, in, o.username)
	if err != nil {
		return err
	}
	password, err := adminPassword(ctx, in)
	if err != nil {
		return err
	}
	var codes []string
	var creds *admin.AdminCreds
	switch {
	case !present:
		codes, creds, err = admin.InitCreds(dir, username, password)
		if errors.Is(err, admin.ErrAdminExists) {
			return errors.New(adminRaceText)
		}
	case o.keep:
		codes, creds, err = reinitKeeping(dir, stderr, username, password)
	default:
		codes, creds, err = admin.ReinitCreds(dir, username, password, false)
	}
	if err != nil {
		return err
	}
	printAdminEnrolment(stderr, in, dir, creds, codes)
	if o.force && !o.keep {
		if err := cleanUpEarlierAdmin(stderr, dir, creds.AdminID); err != nil {
			return err
		}
	}
	fmt.Fprintf(stderr, "Sign in to the panel as %s.\n", creds.Username)
	return nil
}

// runningHubPID is the pid of a hub running for this home, 0 when none.
func runningHubPID(dir string) int {
	if ai, err := agent.ReadAdminInfo(dir); err == nil && processAlive(ai.PID) {
		return ai.PID
	}
	return 0
}

// adminUsername is the --username value when given; else, on a terminal,
// the answer to "Admin username [admin]:" (empty = admin; an invalid answer
// prints the rule and asks again, usernameTries answers in all); else admin,
// so scripts that pipe two password lines keep working.
func adminUsername(ctx stdctx.Context, stderr io.Writer, in adminInitIO, flag string) (string, error) {
	if flag != "" {
		return flag, nil
	}
	if !in.terminal {
		return admin.DefaultUsername, nil
	}
	var lastErr error
	for i := 0; i < usernameTries; i++ {
		line, err := in.readLine(ctx, "Admin username ["+admin.DefaultUsername+"]: ")
		if err != nil {
			return "", fmt.Errorf("reading username: %w", err)
		}
		if line == "" {
			return admin.DefaultUsername, nil
		}
		if lastErr = admin.ValidateUsername(line); lastErr == nil {
			return line, nil
		}
		fmt.Fprintln(stderr, lastErr)
	}
	return "", lastErr
}

// adminPassword asks for the password twice and checks the rule.
func adminPassword(ctx stdctx.Context, in adminInitIO) (string, error) {
	password, err := in.readSecret(ctx, "Admin password (min 12 characters)")
	if err != nil {
		return "", fmt.Errorf("reading password: %w", err)
	}
	if err := admin.ValidatePassword(password); err != nil {
		return "", err
	}
	confirm, err := in.readSecret(ctx, "Confirm password")
	if err != nil {
		return "", fmt.Errorf("reading confirmation: %w", err)
	}
	if password != confirm {
		return "", errors.New("passwords do not match")
	}
	return password, nil
}

// reinitKeeping is --force --keep-tokens-and-webhooks: EnsureAdminID first
// (a pre-G file gets its id and the one-time token binding), then the id is
// kept. When the old id cannot be known (EnsureAdminID failed, or the file
// changed meanwhile), a new id is made and the kept tokens are not rebound.
func reinitKeeping(dir string, stderr io.Writer, username, password string) ([]string, *admin.AdminCreds, error) {
	oldID, ensureErr := admin.EnsureAdminID(dir)
	if errors.Is(ensureErr, admin.ErrCredsBusy) {
		return nil, nil, ensureErr
	}
	codes, creds, err := admin.ReinitCreds(dir, username, password, ensureErr == nil)
	if err != nil {
		return nil, nil, err
	}
	if ensureErr != nil || creds.AdminID != oldID {
		fmt.Fprintln(stderr, keepUnreadText)
	}
	return codes, creds, nil
}

// printAdminEnrolment prints the QR code, the secret as text and the
// recovery codes.
func printAdminEnrolment(stderr io.Writer, in adminInitIO, dir string, creds *admin.AdminCreds, codes []string) {
	hostname, _ := in.hostname()
	uri := admin.GenerateQRURI(admin.TOTPLabel(creds.Username, hostname), creds.TOTPSecret)
	fmt.Fprintln(stderr, "\nScan this QR code with your authenticator app:")
	if err := renderAdminQR(stderr, uri); err != nil {
		fmt.Fprintf(stderr, "QR rendering failed: %v\n", err)
	}
	fmt.Fprintf(stderr, "Or type this secret into the app: %s\n", creds.TOTPSecret)
	fmt.Fprintln(stderr, "\nRecovery codes (store securely; each works once):")
	for _, c := range codes {
		fmt.Fprintf(stderr, "  %s\n", admin.FormatRecoveryCode(c))
	}
	fmt.Fprintf(stderr, "\nAdmin credentials written to %s/admin-creds.json\n", dir)
	fmt.Fprintln(stderr, "Start the web panel with: envmgr parent serve --web")
}

// renderAdminQR draws the QR code; tests replace it to read the URI.
var renderAdminQR = admin.RenderTerminal

// Removal seams for the --force cleanup; tests replace them to fail part-way.
var (
	revokeTokenRecord  = admin.RevokeToken
	removeSubscription = func(dir, id string) error { return webhooks.NewStore(dir).RemoveSubscription(id) }
)

// cleanUpEarlierAdmin is --force's cleanup after the new admin is written:
// it removes every token record bound to another admin id or to none, and
// every webhook subscription (subscriptions are not bound to an admin, and a
// hijacker could have added one). A failure does not undo the new admin; it
// is reported with what remains and exits 1.
func cleanUpEarlierAdmin(stderr io.Writer, dir, newID string) error {
	var stale []string
	tokensKnown := false
	subsKnown := false
	var subIDs []string
	tokensLeft := func(done int) string {
		if !tokensKnown {
			return "an unknown number of"
		}
		return strconv.Itoa(len(stale) - done)
	}
	subsLeft := func(done int) string {
		if !subsKnown {
			return "an unknown number of"
		}
		return strconv.Itoa(len(subIDs) - done)
	}
	recs, err := admin.ListTokens(dir)
	if err != nil {
		return fmt.Errorf(cleanupFailedText, err, tokensLeft(0), subsLeft(0))
	}
	for _, r := range recs {
		if r.AdminID != newID {
			stale = append(stale, r.Name)
		}
	}
	tokensKnown = true
	revoked := 0
	for _, name := range stale {
		if err := revokeTokenRecord(dir, name); err != nil && !errors.Is(err, admin.ErrTokenNotFound) {
			return fmt.Errorf(cleanupFailedText, err, tokensLeft(revoked), subsLeft(0))
		}
		revoked++
	}
	subs, err := webhooks.NewStore(dir).ListSubscriptions()
	if err != nil {
		return fmt.Errorf(cleanupFailedText, err, tokensLeft(revoked), subsLeft(0))
	}
	for _, s := range subs {
		subIDs = append(subIDs, s.ID)
	}
	subsKnown = true
	removed := 0
	for _, id := range subIDs {
		if err := removeSubscription(dir, id); err != nil {
			return fmt.Errorf(cleanupFailedText, err, tokensLeft(revoked), subsLeft(removed))
		}
		removed++
	}
	fmt.Fprintf(stderr, "Earlier admin's API tokens revoked: %d. Webhook subscriptions removed: %d.\n", revoked, removed)
	return nil
}
