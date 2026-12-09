package parent

import (
	"encoding/json"
	"fmt"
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
func createWebhookAddCommand(parent *cobra.Command) {
	var name, rawURL string
	var events []string
	command := newLeaf(parent, "add", "Create a webhook subscription (the signing secret is shown once)", 0,
		func(cmd *cobra.Command, args []string) error {
			if name == "" {
				return fmt.Errorf("--name is required")
			}
			if rawURL == "" {
				return fmt.Errorf("--url is required (https, or plain http only to loopback hosts)")
			}
			if len(events) == 0 {
				return fmt.Errorf("at least one --event is required")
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
			fmt.Fprintln(stderr, "store the signing secret now; it is shown only once and never served back:")
			fmt.Fprintln(stderr, secret)
			// The id closes the line so a script can cut it out: "... id wh-xxxx)".
			fmt.Fprintf(stderr, "subscription %q created (events %s; id %s)\n", sub.Name, strings.Join(sub.Events, ","), sub.ID)
			return nil
		})
	f := command.Flags()
	f.StringVar(&name, "name", "", "subscription name (required)")
	f.StringVar(&rawURL, "url", "", "webhook URL (required; https, or plain http only to loopback hosts)")
	f.StringArrayVar(&events, "event", nil, "event to subscribe, repeatable (required; at least one)")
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
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(views)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tNAME\tURL\tEVENTS\tCREATED")
			for _, v := range views {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", v.ID, v.Name, v.URL, strings.Join(v.Events, ","), fmtTime(v.CreatedAt))
			}
			return tw.Flush()
		})
	command.Flags().BoolVar(&jsonOut, "json", false, "output raw JSON instead of a table")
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
			fmt.Fprintf(cmd.ErrOrStderr(), "removed subscription %q; no further deliveries are made to it\n", args[0])
			return nil
		})
}

// deliveryView is the listing form of one delivery attempt: never the payload
// body and not the internal subscription key.
type deliveryView struct {
	ID          string `json:"id"`
	Event       string `json:"event"`
	Attempt     int    `json:"attempt"`
	Status      string `json:"status"`
	HTTPStatus  int    `json:"httpStatus,omitempty"`
	NextRetryAt string `json:"nextRetryAt,omitempty"`
	TS          string `json:"ts"`
}

func deliveryViews(ds []webhooks.DeliveryAttempt) []deliveryView {
	out := make([]deliveryView, 0, len(ds))
	for _, d := range ds {
		out = append(out, deliveryView{ID: d.ID, Event: d.Event, Attempt: d.Attempt, Status: d.Status, HTTPStatus: d.HTTPStatus, NextRetryAt: d.NextRetryAt, TS: d.TS})
	}
	return out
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
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(views)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tEVENT\tATTEMPT\tSTATUS\tHTTP\tNEXT RETRY\tTS")
			for _, v := range views {
				http := "-"
				if v.HTTPStatus != 0 {
					http = fmt.Sprintf("%d", v.HTTPStatus)
				}
				retry := "-"
				if v.NextRetryAt != "" {
					retry = v.NextRetryAt
				}
				fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\n", v.ID, v.Event, v.Attempt, v.Status, http, retry, v.TS)
			}
			return tw.Flush()
		})
	command.Flags().BoolVar(&jsonOut, "json", false, "output raw JSON instead of a table")
}
