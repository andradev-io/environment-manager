package web

import (
	"net/http"
	"strings"

	"github.com/andradev-io/environment-manager/internal/webhooks"
)

// Webhook subscription and delivery REST endpoints (phase D, design note
// sections 4-5). Every route is covered by the session+CSRF middleware
// wrapping /api/v1 (token callers get scope webhooks:admin via WP-1's
// middleware). Subscription secrets are generated here at create, shown
// once, and never served back.

// RegisterWebhookRest attaches the webhook endpoints to the API mux. The
// orchestrator calls this once from NewHandler after registerPhaseCRest.
func RegisterWebhookRest(api *http.ServeMux, h *apiHandlers) {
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

// store returns the webhook storage for parentDir.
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

func (h *apiHandlers) createWebhookSubscription(w http.ResponseWriter, r *http.Request) {
	var req createSubscriptionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	sub, secret, err := h.webhookStore().AddSubscription(req.Name, req.URL, req.Events)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.log.Printf("webhooks: subscription created id=%s name=%q events=%v", sub.ID, sub.Name, sub.Events)
	writeJSON(w, http.StatusCreated, createSubscriptionResponse{Subscription: viewOf(sub), Secret: secret})
}

func (h *apiHandlers) deleteWebhookSubscription(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "missing id")
		return
	}
	if err := h.webhookStore().RemoveSubscription(id); err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeJSONError(w, http.StatusNotFound, "unknown subscription")
			return
		}
		h.log.Printf("webhooks: delete subscription %s: %v", id, err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.log.Printf("webhooks: subscription deleted id=%s", id)
	writeJSON(w, http.StatusOK, writeResponse{OK: true})
}

type webhookDeliveryView struct {
	ID          string `json:"id"`
	Subscription string `json:"subscription"`
	Event       string `json:"event"`
	Attempt     int    `json:"attempt"`
	Status      string `json:"status"`
	HTTPStatus  int    `json:"httpStatus,omitempty"`
	NextRetryAt string `json:"nextRetryAt,omitempty"`
	TS          string `json:"ts"`
}

type listDeliveriesResponse struct {
	Deliveries []webhookDeliveryView `json:"deliveries"`
}

func (h *apiHandlers) listWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	subID := r.PathValue("id")
	subs, err := h.webhookStore().Deliveries(subID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeJSONError(w, http.StatusNotFound, "unknown subscription")
			return
		}
		h.log.Printf("webhooks: deliveries for %s: %v", subID, err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := make([]webhookDeliveryView, 0, len(subs))
	for _, d := range subs {
		// The payload body is never listed; only metadata leaves the API.
		out = append(out, webhookDeliveryView{
			ID: d.ID, Subscription: d.Subscription, Event: d.Event,
			Attempt: d.Attempt, Status: d.Status, HTTPStatus: d.HTTPStatus,
			NextRetryAt: d.NextRetryAt, TS: d.TS,
		})
	}
	writeJSON(w, http.StatusOK, listDeliveriesResponse{Deliveries: out})
}

type resendResponse struct {
	OK       bool                  `json:"ok"`
	Delivery webhookDeliveryView   `json:"delivery"`
}

func (h *apiHandlers) resendWebhookDelivery(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "missing id")
		return
	}
	rec, err := h.webhookStore().Resend(id)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeJSONError(w, http.StatusNotFound, "unknown delivery")
			return
		}
		h.log.Printf("webhooks: resend %s: %v", id, err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.log.Printf("webhooks: resent delivery %s as %s (status %s)", id, rec.ID, rec.Status)
	writeJSON(w, http.StatusOK, resendResponse{OK: true, Delivery: webhookDeliveryView{
		ID: rec.ID, Subscription: rec.Subscription, Event: rec.Event,
		Attempt: rec.Attempt, Status: rec.Status, HTTPStatus: rec.HTTPStatus,
		NextRetryAt: rec.NextRetryAt, TS: rec.TS,
	}})
}
