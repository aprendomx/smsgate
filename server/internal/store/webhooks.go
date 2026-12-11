package store

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/aprendomx/smsgate/server/internal/core"
)

// Webhook es un destino de eventos.
type Webhook struct {
	ID        string
	URL       string
	Secret    string
	Events    []string
	NoContent bool
	Active    bool
}

const webhookCols = `SELECT id, url, secret, events, no_content, active FROM webhooks`

func scanWebhook(scan func(...any) error) (h Webhook, err error) {
	var events string
	err = scan(&h.ID, &h.URL, &h.Secret, &events, &h.NoContent, &h.Active)
	h.Events = splitList(events)
	return h, err
}

// AddWebhook da de alta un webhook. La URL debe venir validada.
func (s *Store) AddWebhook(ctx context.Context, url, events string, noContent bool) (Webhook, error) {
	list := splitList(events)
	if len(list) == 0 {
		return Webhook{}, core.Errorf("invalid_request", "faltan los eventos")
	}
	for _, e := range list {
		if !slices.Contains(Events, e) {
			return Webhook{}, core.Errorf("invalid_request", "evento desconocido: %s (opciones: %s)", e, strings.Join(Events, ", "))
		}
	}
	h := Webhook{newID(), url, core.NewToken(core.WebhookSecretPrefix), list, noContent, true}
	_, err := s.db.ExecContext(ctx, `INSERT INTO webhooks (id, url, secret, events, no_content, created_at) VALUES (?,?,?,?,?,?)`,
		h.ID, h.URL, h.Secret, strings.Join(list, ","), noContent, s.now())
	return h, err
}

// Webhooks lista los webhooks.
func (s *Store) Webhooks(ctx context.Context) ([]Webhook, error) {
	return collect(ctx, s.db, scanWebhook, webhookCols+` ORDER BY id`)
}

// Webhook busca un webhook.
func (s *Store) Webhook(ctx context.Context, id string) (Webhook, error) {
	return one(collect(ctx, s.db, scanWebhook, webhookCols+` WHERE id = ?`, id))
}

// RemoveWebhook borra un webhook y sus entregas.
func (s *Store) RemoveWebhook(ctx context.Context, id string) error {
	return affected(s.db.ExecContext(ctx, `DELETE FROM webhooks WHERE id = ?`, id))
}

// Delivery es una entrega pendiente.
type Delivery struct {
	ID        string
	WebhookID string
	URL       string
	Secret    string
	Event     string
	Body      []byte
	Attempts  int // intentos ya hechos
}

// DueDeliveries devuelve las entregas que toca intentar.
func (s *Store) DueDeliveries(ctx context.Context, limit int) ([]Delivery, error) {
	return collect(ctx, s.db, func(scan func(...any) error) (d Delivery, err error) {
		err = scan(&d.ID, &d.WebhookID, &d.URL, &d.Secret, &d.Event, &d.Body, &d.Attempts)
		return d, err
	}, `SELECT d.id, h.id, h.url, h.secret, d.event_type, d.body, d.attempts
		FROM webhook_deliveries d JOIN webhooks h ON h.id = d.webhook_id
		WHERE d.status = 'pending' AND d.next_attempt_at <= ? ORDER BY d.next_attempt_at, d.id LIMIT ?`, s.now(), limit)
}

// Attempt es el resultado de un intento de entrega.
type Attempt struct {
	OK    bool
	Code  int    // 0 si no hubo respuesta
	Err   string // sin datos sensibles
	Retry time.Duration
}

// FinishAttempt guarda el resultado; sin OK ni Retry la entrega queda fallida.
func (s *Store) FinishAttempt(ctx context.Context, id string, a Attempt) error {
	now := s.now()
	status, next, finished := "pending", now+core.Time(a.Retry.Milliseconds()), (*core.Time)(nil)
	switch {
	case a.OK:
		status, finished = "ok", &now
	case a.Retry <= 0:
		status, finished = "failed", &now
	}
	var code *int
	if a.Code != 0 {
		code = &a.Code
	}
	_, err := s.db.ExecContext(ctx, `UPDATE webhook_deliveries SET status = ?, attempts = attempts + 1, next_attempt_at = ?,
		response_code = ?, last_error = ?, finished_at = ? WHERE id = ?`, status, next, code, nullable(a.Err), finished, id)
	return err
}

// PurgeDeliveries borra las entregas terminadas hace más de age.
func (s *Store) PurgeDeliveries(ctx context.Context, age time.Duration) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM webhook_deliveries WHERE finished_at < ?`, s.now()-core.Time(age.Milliseconds()))
	return err
}
