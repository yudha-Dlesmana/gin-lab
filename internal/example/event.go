package example

import (
	"context"
	"encoding/json"
	"fmt"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/messaging"
)

const (
	RoutingRequestCreated   = "request.created"
	RoutingRequestCancelled = "request.cancelled"
)

type eventLine struct {
	ResourceCode string `json:"resource_code"`
	Qty          int32  `json:"qty"`
}

func eventLines(lines []RequestLine) []eventLine {
	out := make([]eventLine, 0, len(lines))
	for _, l := range lines {
		out = append(out, eventLine{ResourceCode: l.ResourceCode, Qty: l.Qty})
	}

	return out
}

type requestCreated struct {
	RequestID      string      `json:"request_id"`
	Requester      string      `json:"requester"`
	IdempotencyKey string      `json:"idempotency_key"`
	Currency       string      `json:"currency"`
	Lines          []eventLine `json:"lines"`
}

func newRequestCreated(req Request, key string) requestCreated {
	return requestCreated{
		RequestID:      req.ID,
		Requester:      req.Requester,
		IdempotencyKey: key,
		Currency:       req.Currency,
		Lines:          eventLines(req.RequestLines),
	}
}

type requestCancelled struct {
	RequestID string      `json:"request_id"`
	Lines     []eventLine `json:"lines"`
}

func newRequestCancelled(req Request) requestCancelled {
	return requestCancelled{
		RequestID: req.ID,
		Lines:     eventLines(req.RequestLines),
	}
}

type EventHandler struct {
	svc *Service
}

func NewEventHandler(svc *Service) *EventHandler {
	return &EventHandler{svc: svc}
}

func (h *EventHandler) RequestCreated(
	ctx context.Context,
	m messaging.Message,
) error {
	var e requestCreated
	if err := json.Unmarshal(m.Body, &e); err != nil {
		return fmt.Errorf("%w: decode %s: %w", messaging.ErrPermanent, m.RoutingKey, err)
	}
	if e.RequestID == "" || e.IdempotencyKey == "" {
		return fmt.Errorf("%w: %s without request_id or idempotency_key", messaging.ErrPermanent, m.RoutingKey)
	}

	err := h.svc.ProcessCreated(ctx, e)
	if apperror.IsCode(err, apperror.CodeNotFound) {
		return fmt.Errorf("%w: %w", messaging.ErrPermanent, err)
	}

	return err
}

func (h *EventHandler) RequestCancelled(
	ctx context.Context,
	m messaging.Message,
) error {
	var e requestCancelled
	if err := json.Unmarshal(m.Body, &e); err != nil {
		return fmt.Errorf("%w: decode %s: %w", messaging.ErrPermanent, m.RoutingKey, err)
	}
	if e.RequestID == "" {
		return fmt.Errorf("%w: %s without request_id", messaging.ErrPermanent, m.RoutingKey)
	}

	h.svc.ProcessCancelled(ctx, e)

	return nil

}
