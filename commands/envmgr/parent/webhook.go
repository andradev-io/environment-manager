package parent

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/webhooks"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// webhookStore returns the webhook storage rooted at the hub state dir.
func webhookStore() (*webhooks.Store, error) {
	dir, err := agent.ParentDir()
	if err != nil {
		return nil, err
	}
	return webhooks.NewStore(dir), nil
}

// createWebhookCommand builds `envmgr parent webhook` (add, list, remove, deliveries).
func createWebhookCommand(_ *context.EnvContext, parent *cobra.Command) *cobra.Command {
	command := newGroup(parent, "webhook", "Manage outgoing webhook subscriptions")
	createWebhookAddCommand(command)
	createWebhookListCommand(command)
	createWebhookRemoveCommand(command)
	createWebhookDeliveriesCommand(command)
	return command
}

// parent webhook add --name X --url https://... --event machine.online [--event ...]
//
// The signing secret alone goes to stdout, every message to stderr (decision
// D19), so SECRET=$(envmgr parent webhook add ...) captures it.
func createWebhookAddCommand(parent *cobra.Command) {
	var name, rawURL string
	var events []string
	command := newLeaf(parent, "add", "Create a webhook subscription (the signing secret is printed once, alone on stdout)", 0,
		func(cmd *cobra.Command, args []string) error {
			if name == "" {
				return fmt.Errorf("--name is required")
			}
			if rawURL == "" {
				return fmt.Errorf("--url is required (https, or plain http only to loopback hosts)")
			}
			if len(events) == 0 {
				// Name every event, as the unknown-event error does, so nobody
				// needs the docs to pick one.
				return fmt.Errorf("at least one --event is required (valid: %s)", eventChoices())
			}
			st, err := webhookStore()
			if err != nil {
				return err
			}
			sub, secret, err := st.AddSubscription(name, rawURL, events)
			if err != nil {
				return err
			}
			stderr := cmd.ErrOrStderr()
			// The id closes the line so a script can cut it out: "... id wh-xxxx)".
			fmt.Fprintf(stderr, "subscription %q created (events %s; id %s)\n", sub.Name, safeText(strings.Join(sub.Events, ",")), safeText(sub.ID))
			if waiting := reservedOf(sub.Events); len(waiting) > 0 {
				fmt.Fprintf(stderr, "note: %s %s not emitted yet (reserved for a later phase); the subscription receives nothing for %s until then\n",
					safeText(strings.Join(waiting, ", ")), isAre(len(waiting)), itThem(len(waiting)))
			}
			fmt.Fprintln(stderr, "store the signing secret now; it is shown only once and never served back:")
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), secret); err != nil {
				// Nobody holds the secret, so nobody can verify a delivery:
				// say how to get rid of the subscription.
				return fmt.Errorf("subscription %q was created but its signing secret could not be written to stdout (%w); remove it with 'envmgr parent webhook remove %s' and add it again", sub.Name, err, safeText(sub.ID))
			}
			return nil
		})
	f := command.Flags()
	f.StringVar(&name, "name", "", "subscription name (required)")
	f.StringVar(&rawURL, "url", "", "webhook URL (required; https, or plain http only to loopback hosts)")
	// The names come from the store's own vocabulary, in its order.
	f.StringArrayVar(&events, "event", nil, "event to subscribe, repeatable (required; at least one): "+eventChoices())
}

// eventChoices names every event a subscription accepts, in the order of
// webhooks.Events: the emitted ones, then the reserved ones under a marker,
// since nothing emits those yet.
func eventChoices() string {
	text := strings.Join(webhooks.EmittedEvents(), ", ")
	if reserved := webhooks.ReservedEvents(); len(reserved) > 0 {
		text += "; not emitted yet: " + strings.Join(reserved, ", ")
	}
	return text
}

// reservedOf returns the events of events that nothing emits yet.
func reservedOf(events []string) []string {
	var out []string
	for _, e := range events {
		if webhooks.Reserved(e) {
			out = append(out, e)
		}
	}
	return out
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

func itThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// subView is the listing form of a subscription: the signing secret is never
// part of it.
type subView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	Events    []string  `json:"events"`
	CreatedAt time.Time `json:"createdAt"`
}

func subViews(subs []webhooks.Subscription) []subView {
	out := make([]subView, 0, len(subs))
	for _, s := range subs {
		out = append(out, subView{ID: s.ID, Name: s.Name, URL: s.URL, Events: s.Events, CreatedAt: s.CreatedAt})
	}
	return out
}

// parent webhook list [--json]
func createWebhookListCommand(parent *cobra.Command) {
	var jsonOut bool
	command := newLeaf(parent, "list", "List webhook subscriptions (never the signing secret)", 0,
		func(cmd *cobra.Command, args []string) error {
			st, err := webhookStore()
			if err != nil {
				return err
			}
			subs, err := st.ListSubscriptions()
			if err != nil {
				return err
			}
			views := subViews(subs)
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), views)
			}
			return writeSubscriptionTable(cmd.OutOrStdout(), views)
		})
	command.Flags().BoolVar(&jsonOut, "json", false, "output raw JSON instead of a table")
}

// writeSubscriptionTable prints the subscription listing. A holder of a
// webhooks:admin token chooses the name and the URL through the HTTP API, so
// every text cell goes through safeText: a crafted name cannot hide its row.
func writeSubscriptionTable(w io.Writer, views []subView) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tURL\tEVENTS\tCREATED")
	for _, v := range views {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", safeText(v.ID), safeText(v.Name), safeText(v.URL), safeText(strings.Join(v.Events, ",")), fmtTime(v.CreatedAt))
	}
	return tw.Flush()
}

// parent webhook remove <id>
func createWebhookRemoveCommand(parent *cobra.Command) {
	newLeaf(parent, "remove <id>", "Delete a webhook subscription by id", 1,
		func(cmd *cobra.Command, args []string) error {
			st, err := webhookStore()
			if err != nil {
				return err
			}
			if err := st.RemoveSubscription(args[0]); err != nil {
				return err
			}
			// A running hub reads the subscriptions again for every event and
			// before every retry (decision D13); an attempt already on the
			// wire may still land.
			fmt.Fprintf(cmd.ErrOrStderr(), "removed subscription %q; it gets no new deliveries, and retries still waiting stop before their next attempt\n", args[0])
			return nil
		})
}

// deliveryView is the listing form of one delivery attempt: never the payload
// body and not the internal subscription key. Error says why an attempt
// failed or will be retried; ResendOf names the delivery a resend repeats.
type deliveryView struct {
	ID          string `json:"id"`
	Event       string `json:"event"`
	Attempt     int    `json:"attempt"`
	Status      string `json:"status"`
	HTTPStatus  int    `json:"httpStatus,omitempty"`
	NextRetryAt string `json:"nextRetryAt,omitempty"`
	TS          string `json:"ts"`
	Error       string `json:"error,omitempty"`
	ResendOf    string `json:"resendOf,omitempty"`
}

func deliveryViews(ds []webhooks.DeliveryAttempt) []deliveryView {
	out := make([]deliveryView, 0, len(ds))
	for _, d := range ds {
		out = append(out, deliveryView{ID: d.ID, Event: d.Event, Attempt: d.Attempt, Status: d.Status, HTTPStatus: d.HTTPStatus,
			NextRetryAt: d.NextRetryAt, TS: d.TS, Error: d.Error, ResendOf: d.ResendOf})
	}
	return out
}

// writeDeliveryTable prints the delivery attempts. The error text can quote
// what a receiver answered (a TLS certificate name, say), so every text cell
// goes through safeText.
func writeDeliveryTable(w io.Writer, views []deliveryView) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tEVENT\tATTEMPT\tSTATUS\tHTTP\tNEXT RETRY\tTS\tRESEND OF\tERROR")
	for _, v := range views {
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\n", safeText(v.ID), safeText(v.Event), v.Attempt, safeText(v.Status),
			orDash(httpText(v.HTTPStatus)), orDash(safeText(v.NextRetryAt)), safeText(v.TS), orDash(safeText(v.ResendOf)), orDash(safeText(v.Error)))
	}
	return tw.Flush()
}

// httpText shows an HTTP status code; 0 means the receiver never answered.
func httpText(code int) string {
	if code == 0 {
		return ""
	}
	return strconv.Itoa(code)
}

// orDash shows "-" for an empty cell.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// parent webhook deliveries <subscription-id> [--json]
func createWebhookDeliveriesCommand(parent *cobra.Command) {
	var jsonOut bool
	command := newLeaf(parent, "deliveries <subscription-id>", "Show the delivery attempts recorded for a subscription", 1,
		func(cmd *cobra.Command, args []string) error {
			st, err := webhookStore()
			if err != nil {
				return err
			}
			ds, err := st.Deliveries(args[0])
			if err != nil {
				return err
			}
			views := deliveryViews(ds)
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), views)
			}
			return writeDeliveryTable(cmd.OutOrStdout(), views)
		})
	command.Flags().BoolVar(&jsonOut, "json", false, "output raw JSON instead of a table")
}
