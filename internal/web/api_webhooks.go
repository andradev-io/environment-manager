package web

import (
	"errors"
	"net/http"

	"github.com/andradev-io/environment-manager/internal/webhooks"
)

// Webhook subscription and delivery REST endpoints (phase D, design note
// sections 4-5). Every route is covered by the session+CSRF middleware
// wrapping /api/v1 (token callers get scope webhooks:admin via WP-1's
// middleware). Subscription secrets are generated here at create, shown
// once, and never served back. Create, delete and resend are audited (D12).

// RegisterWebhookRest attaches the webhook endpoints to the API mux. The
// orchestrator calls this once from NewHandler after registerPhaseCRest.
func RegisterWebhookRest(api routeRegistrar, h *apiHandlers) {
	api.HandleFunc("GET /api/v1/webhooks/subscriptions", h.listWebhookSubscriptions)
	api.HandleFunc("POST /api/v1/webhooks/subscriptions", h.createWebhookSubscription)
	api.HandleFunc("DELETE /api/v1/webhooks/subscriptions/{id}", h.deleteWebhookSubscription)
	api.HandleFunc("GET /api/v1/webhooks/subscriptions/{id}/deliveries", h.listWebhookDeliveries)
	api.HandleFunc("POST /api/v1/webhooks/deliveries/{id}/resend", h.resendWebhookDelivery)
}

type webhookSubscriptionView struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	Events    []string `json:"events"`
	CreatedAt string   `json:"createdAt"`
	HasSecret bool     `json:"hasSecret"`
}

type listSubscriptionsResponse struct {
	Subscriptions []webhookSubscriptionView `json:"subscriptions"`
}

type createSubscriptionRequest struct {
	Name   string   `json:"name"`
	URL    string   `json:"url"`
	Events []string `json:"events"`
}

type createSubscriptionResponse struct {
	Subscription webhookSubscriptionView `json:"subscription"`
	Secret       string                  `json:"secret"`
}

// webhookStore returns the webhook storage for parentDir.
func (h *apiHandlers) webhookStore() *webhooks.Store {
	return webhooks.NewStore(h.parentDir)
}

func viewOf(s webhooks.Subscription) webhookSubscriptionView {
	return webhookSubscriptionView{
		ID: s.ID, Name: s.Name, URL: s.URL, Events: s.Events,
		CreatedAt: s.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
		HasSecret: s.Secret != "",
	}
}

// hdlValidObjectID reports whether id can name a subscription or a delivery
// (the store issues "wh-<hex>" and "dl-<hex>"). Anything else cannot exist,
// so it is answered as unknown without reaching the store, a log line or
// the audit log.
func hdlValidObjectID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// hdlSubscriptionCreateError maps an AddSubscription error onto the HTTP
// answer. Validation errors answer 400 and a duplicate name or a full list
// 409, with the error's own text (the webhooks package keeps it free of
// paths and secrets); anything else is a storage fault whose text (it holds
// the hub's paths) stays in the hub log: logged reports whether the caller
// must log it. A 400 is never audited, so its text gets the longer answer
// bound: the unknown event error lists every valid event and must arrive
// whole. A 409 text is audited and keeps the audit bound.
func hdlSubscriptionCreateError(err error) (status int, msg string, logged bool) {
	switch {
	case errors.Is(err, webhooks.ErrBadName), errors.Is(err, webhooks.ErrBadURL),
		errors.Is(err, webhooks.ErrNoEvents), errors.Is(err, webhooks.ErrBadEvent):
		return http.StatusBadRequest, hdlAnswerText(err.Error()), false
	case errors.Is(err, webhooks.ErrDuplicateName), errors.Is(err, webhooks.ErrTooMany):
		return http.StatusConflict, hdlAuditText(err.Error()), false
	default:
		return http.StatusInternalServerError, "internal error", true
	}
}

func (h *apiHandlers) listWebhookSubscriptions(w http.ResponseWriter, r *http.Request) {
	subs, err := h.webhookStore().ListSubscriptions()
	if err != nil {
		h.log.Printf("webhooks: list subscriptions: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := make([]webhookSubscriptionView, 0, len(subs))
	for _, s := range subs {
		out = append(out, viewOf(s))
	}
	writeJSON(w, http.StatusOK, listSubscriptionsResponse{Subscriptions: out})
}

// createWebhookSubscription handles POST /api/v1/webhooks/subscriptions
// {name, url, events} -> 201 {subscription, secret}. A refused request that
// failed validation is not audited (nothing was attempted); every other
// outcome is.
func (h *apiHandlers) createWebhookSubscription(w http.ResponseWriter, r *http.Request) {
	var req createSubscriptionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ae := &auditEntry{Op: "webhooks.subscription.create", Target: req.Name}
	sub, secret, err := h.webhookStore().AddSubscription(req.Name, req.URL, req.Events)
	if err != nil {
		status, msg, logged := hdlSubscriptionCreateError(err)
		if logged {
			h.log.Printf("webhooks: create subscription %q: %v", hdlAuditText(req.Name), err)
		}
		if status != http.StatusBadRequest {
			h.hdlAuditResult(r, ae, false, msg)
		}
		writeJSONError(w, status, msg)
		return
	}
	h.log.Printf("webhooks: subscription created id=%s name=%q events=%v", sub.ID, hdlAuditText(sub.Name), sub.Events)
	ae.Target = sub.Name + " (" + sub.ID + ")"
	h.hdlAuditResult(r, ae, true, "")
	writeJSON(w, http.StatusCreated, createSubscriptionResponse{Subscription: viewOf(sub), Secret: secret})
}

// deleteWebhookSubscription handles DELETE
// /api/v1/webhooks/subscriptions/{id}: 404 for an unknown id.
func (h *apiHandlers) deleteWebhookSubscription(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !hdlValidObjectID(id) {
		writeJSONError(w, http.StatusNotFound, "unknown subscription")
		return
	}
	ae := &auditEntry{Op: "webhooks.subscription.delete", Target: id}
	if err := h.webhookStore().RemoveSubscription(id); err != nil {
		if errors.Is(err, webhooks.ErrNotFound) {
			h.hdlAuditResult(r, ae, false, "subscription not found")
			writeJSONError(w, http.StatusNotFound, "unknown subscription")
			return
		}
		h.log.Printf("webhooks: delete subscription %s: %v", id, err)
		h.hdlAuditResult(r, ae, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.log.Printf("webhooks: subscription deleted id=%s", id)
	h.hdlAuditResult(r, ae, true, "")
	writeJSON(w, http.StatusOK, writeResponse{OK: true})
}

// webhookDeliveryView is one logged attempt as the API lists it: metadata,
// the short failure reason and the delivery it re-sends, never the payload.
type webhookDeliveryView struct {
	ID           string `json:"id"`
	Subscription string `json:"subscription"`
	Event        string `json:"event"`
	Attempt      int    `json:"attempt"`
	Status       string `json:"status"`
	HTTPStatus   int    `json:"httpStatus,omitempty"`
	NextRetryAt  string `json:"nextRetryAt,omitempty"`
	TS           string `json:"ts"`
	Error        string `json:"error,omitempty"`
	ResendOf     string `json:"resendOf,omitempty"`
}

type listDeliveriesResponse struct {
	Deliveries []webhookDeliveryView `json:"deliveries"`
}

// listWebhookDeliveries handles GET
// /api/v1/webhooks/subscriptions/{id}/deliveries: one record per attempt,
// newest first.
func (h *apiHandlers) listWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	subID := r.PathValue("id")
	if !hdlValidObjectID(subID) {
		writeJSONError(w, http.StatusNotFound, "unknown subscription")
		return
	}
	attempts, err := h.webhookStore().Deliveries(subID)
	if err != nil {
		if errors.Is(err, webhooks.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "unknown subscription")
			return
		}
		h.log.Printf("webhooks: deliveries for %s: %v", subID, err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	// The store already lists attempts newest first, across the current and
	// the rotated logs.
	out := make([]webhookDeliveryView, 0, len(attempts))
	for _, d := range attempts {
		// The payload body is never listed; only metadata leaves the API.
		out = append(out, webhookDeliveryView{
			ID: d.ID, Subscription: d.Subscription, Event: d.Event,
			Attempt: d.Attempt, Status: d.Status, HTTPStatus: d.HTTPStatus,
			NextRetryAt: d.NextRetryAt, TS: d.TS, Error: d.Error, ResendOf: d.ResendOf,
		})
	}
	writeJSON(w, http.StatusOK, listDeliveriesResponse{Deliveries: out})
}

// resendResponse is the 202 answer of a resend: the id of the NEW delivery
// that carries the stored payload again (D14).
type resendResponse struct {
	DeliveryID string `json:"deliveryId"`
}

// resendWebhookDelivery handles POST /api/v1/webhooks/deliveries/{id}/resend.
// The stored payload is re-queued through the running dispatcher as a new
// delivery under the normal retry and concurrency rules (D14), so the
// request never waits on the receiver: 202 with the new id, 404 for an
// unknown delivery or a removed subscription, 503 when the queue is full or
// no dispatcher runs in this process.
func (h *apiHandlers) resendWebhookDelivery(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !hdlValidObjectID(id) {
		writeJSONError(w, http.StatusNotFound, "unknown delivery")
		return
	}
	ae := &auditEntry{Op: "webhooks.delivery.resend", Target: id}
	resender, ok := h.hub.Notifier().(webhooks.Resender)
	if !ok {
		h.log.Printf("webhooks: resend %s: webhook delivery is not running", id)
		h.hdlAuditResult(r, ae, false, "webhook delivery is not running")
		writeJSONError(w, http.StatusServiceUnavailable, "webhook delivery is not running")
		return
	}
	newID, err := resender.Resend(id)
	switch {
	case err == nil:
	case errors.Is(err, webhooks.ErrNotFound):
		h.hdlAuditResult(r, ae, false, "delivery not found")
		writeJSONError(w, http.StatusNotFound, "unknown delivery")
		return
	case errors.Is(err, webhooks.ErrQueueFull):
		h.hdlAuditResult(r, ae, false, "delivery queue is full")
		writeJSONError(w, http.StatusServiceUnavailable, "delivery queue is full, try again later")
		return
	default:
		h.log.Printf("webhooks: resend %s: %v", id, err)
		h.hdlAuditResult(r, ae, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.log.Printf("webhooks: delivery %s queued again as %s", id, newID)
	ae.Target = id + " as " + newID
	h.hdlAuditResult(r, ae, true, "")
	writeJSON(w, http.StatusAccepted, resendResponse{DeliveryID: newID})
}
