package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/badilhq/badil/internal/forge"
)

// countDelivery records a delivery answered with status. event is the
// event label: the Name of a verified delivery, or "unverified".
func (s *Server) countDelivery(event string, status int) {
	s.metrics.WebhookDelivery(event, strconv.Itoa(status))
}

// handleWebhook has the forge verify, parse and check the delivery
// (forge.WebhookParser.ParseWebhook), then dispatches it to a per-event
// handler. A rejected signature gets 401, and a delivery from any other
// installation, or without one, gets 403. Parse and dispatch failures are
// answered with 200: the delivery is authentic and there is nothing to
// re-queue, so a non-2xx would only flag it as failed in Recent Deliveries.
// GitHub does not automatically redeliver failed deliveries. Every delivery
// is counted with its status; its event is "unverified" until the signature
// is checked, since the event type is not covered by the signature.
func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	ev, err := s.webhooks.ParseWebhook(r)
	switch {
	case errors.Is(err, forge.ErrUnverified):
		s.countDelivery("unverified", http.StatusUnauthorized)
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	case errors.Is(err, forge.ErrForbidden):
		s.countDelivery(ev.Name, http.StatusForbidden)
		http.Error(w, "installation not allowed", http.StatusForbidden)
		return
	case err != nil:
		s.countDelivery(ev.Name, http.StatusOK)
		w.WriteHeader(http.StatusOK)
		return
	}

	// Backstop: a handler that panics would, without recovery, surface as a
	// 500 that marks the delivery failed. Recover, log, 200.
	defer func() {
		if rec := recover(); rec != nil {
			slog.ErrorContext(ctx, "webhook handler panicked",
				slog.String("event", ev.Name), slog.Any("panic", rec))
		}
		s.countDelivery(ev.Name, http.StatusOK)
		w.WriteHeader(http.StatusOK)
	}()

	s.dispatchEvent(ctx, ev)
}

// dispatchEvent routes a pull request, push or issue comment event to its
// handler. The forge already logged the other events.
func (s *Server) dispatchEvent(ctx context.Context, ev forge.Event) {
	switch ev.Kind {
	case forge.KindPullRequest:
		s.handlePullRequest(ctx, ev)
	case forge.KindPush:
		s.app.OnPush(ctx, ev.Push)
	case forge.KindIssueComment:
		s.app.OnComment(ctx, ev.Comment)
	case forge.KindOther:
	}
}

func (s *Server) handlePullRequest(ctx context.Context, ev forge.Event) {
	e := ev.PullRequest
	slog.InfoContext(ctx, "webhook pull_request",
		slog.String("action", e.Action),
		slog.String("repo", e.FullName),
		slog.Int("pr_number", e.Number),
		slog.String("head_ref", e.HeadRef),
		slog.String("head_sha", e.HeadSHA),
		slog.String("pr_author", e.Author),
	)
	s.app.OnPullRequest(ctx, e)
}
