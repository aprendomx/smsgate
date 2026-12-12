package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/proto"
)

const (
	replyWindow    = 72 * time.Hour // para calcular in_reply_to
	outcomeTimeout = 72 * time.Hour // espera máxima de un mensaje despachado
	// Margen entre el reloj del SMSC, que solo tiene segundos, y el del servidor.
	replySkew = 10 * time.Second
)

// Message es un SMS saliente.
type Message struct {
	ID           string      `json:"id"`
	RequestID    *string     `json:"request_id"`
	PhoneID      string      `json:"phone_id"`
	SIM          *int        `json:"sim"`
	To           string      `json:"to"`
	Content      string      `json:"content,omitempty"` // vacío solo en webhooks
	Status       core.Status `json:"status"`
	Error        *string     `json:"error"`
	Attempts     int         `json:"attempts"`
	Parts        int         `json:"parts"`
	CreatedAt    core.Time   `json:"created_at"`
	ExpiresAt    core.Time   `json:"expires_at"`
	DispatchedAt *core.Time  `json:"dispatched_at"`
	SentAt       *core.Time  `json:"sent_at"`
	DeliveredAt  *core.Time  `json:"delivered_at"`
	FailedAt     *core.Time  `json:"failed_at"`
	ExpiredAt    *core.Time  `json:"expired_at"`
}

const messageCols = `SELECT id, request_id, phone_id, sim, to_number, content, status, error, attempts, parts,
	created_at, expires_at, dispatched_at, sent_at, delivered_at, failed_at, expired_at FROM messages`

func scanMessage(scan func(...any) error) (m Message, err error) {
	err = scan(&m.ID, &m.RequestID, &m.PhoneID, &m.SIM, &m.To, &m.Content, &m.Status, &m.Error, &m.Attempts, &m.Parts,
		&m.CreatedAt, &m.ExpiresAt, &m.DispatchedAt, &m.SentAt, &m.DeliveredAt, &m.FailedAt, &m.ExpiredAt)
	return m, err
}

// NewMessages es una solicitud de envío.
type NewMessages struct {
	APIKeyID  string // vacío si viene del CLI
	RequestID string // solo se usa con APIKeyID
	To        []string
	Content   string
	PhoneID   string   // vacío para usar el único teléfono activo
	Phones    []string // los de la llave; vacío, cualquiera
	SIM       *int
}

// Accepted es un mensaje creado o recuperado por idempotencia.
type Accepted struct {
	ID        string      `json:"id"`
	To        string      `json:"to"`
	Status    core.Status `json:"status"`
	Parts     int         `json:"parts"`
	Duplicate bool        `json:"duplicate"`
	PhoneID   string      `json:"-"`
}

// Rejected es un destinatario al que no se enviará.
type Rejected struct {
	To   string `json:"to"`
	Code string `json:"code"`
}

// CreateMessages encola un mensaje por destinatario.
func (s *Store) CreateMessages(ctx context.Context, r NewMessages) ([]Accepted, []Rejected, error) {
	if strings.TrimSpace(r.Content) == "" {
		return nil, nil, core.Errorf("invalid_request", "content no puede estar vacío")
	}
	if len(r.To) == 0 || len(r.To) > 100 {
		return nil, nil, core.Errorf("invalid_request", "to debe tener entre 1 y 100 destinatarios")
	}
	if len(r.RequestID) > 128 {
		return nil, nil, core.Errorf("invalid_request", "request_id admite hasta 128 caracteres")
	}
	parts := core.CountParts(r.Content)
	if parts > core.MaxParts {
		return nil, nil, core.Errorf("invalid_request", "content ocupa %d partes; el máximo es %d", parts, core.MaxParts)
	}
	spec, err := json.Marshal([]any{r.Content, r.PhoneID, r.SIM})
	if err != nil {
		return nil, nil, err
	}
	hash := sha256.Sum256(spec)

	var keyID, reqID *string
	if r.APIKeyID != "" {
		keyID = &r.APIKeyID
		if r.RequestID != "" {
			reqID = &r.RequestID
		}
	}
	accepted, rejected := []Accepted{}, []Rejected{}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if reqID != nil {
			var prev []byte
			err := tx.QueryRowContext(ctx, `SELECT request_hash FROM messages WHERE api_key_id = ? AND request_id = ? LIMIT 1`,
				keyID, reqID).Scan(&prev)
			if err != nil && !isNoRows(err) {
				return err
			}
			if err == nil && !bytes.Equal(prev, hash[:]) {
				return core.Errorf("request_id_conflict", "request_id ya se usó con otro contenido, teléfono o SIM")
			}
		}
		phoneID := ""
		seen := map[string]bool{}
		for _, raw := range r.To {
			to, err := core.NormalizeNumber(raw)
			if err != nil {
				rejected = append(rejected, Rejected{raw, "invalid_number"})
				continue
			}
			if seen[to] {
				continue
			}
			seen[to] = true
			if reqID != nil {
				m, err := one(collect(ctx, tx, scanMessage, messageCols+` WHERE api_key_id = ? AND request_id = ? AND to_number = ?`,
					keyID, reqID, to))
				if err == nil {
					accepted = append(accepted, Accepted{m.ID, to, m.Status, m.Parts, true, m.PhoneID})
					continue
				} else if err != ErrNotFound {
					return err
				}
			}
			if out, err := s.optedOut(ctx, tx, to); err != nil {
				return err
			} else if out {
				rejected = append(rejected, Rejected{to, "opted_out"})
				continue
			}
			if phoneID == "" {
				if phoneID, err = pickPhone(ctx, tx, r.PhoneID, r.Phones); err != nil {
					return err
				}
			}
			id, now := newID(), s.now()
			if _, err := tx.ExecContext(ctx, `INSERT INTO messages (id, api_key_id, request_id, request_hash, phone_id, sim,
				to_number, content, parts, status, created_at, expires_at) VALUES (?,?,?,?,?,?,?,?,?,'queued',?,?)`,
				id, keyID, reqID, hash[:], phoneID, r.SIM, to, r.Content, parts, now,
				now+core.Time(s.opt.MessageTTL.Milliseconds())); err != nil {
				return err
			}
			if err := addEvent(ctx, tx, id, event{status: core.Queued, at: now}, true, now); err != nil {
				return err
			}
			accepted = append(accepted, Accepted{id, to, core.Queued, parts, false, phoneID})
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return accepted, rejected, nil
}

func pickPhone(ctx context.Context, tx *sql.Tx, want string, allowed []string) (string, error) {
	if want != "" && len(allowed) > 0 && !slices.Contains(allowed, want) {
		return "", core.Errorf("forbidden", "la llave no puede usar ese teléfono")
	}
	phones, err := collect(ctx, tx, scanPhone, phoneCols+` WHERE revoked_at IS NULL AND (?1 = '' OR id = ?1)
		AND (?2 = '' OR id IN (SELECT value FROM json_each(?2))) LIMIT 2`, want, scope(allowed))
	if err != nil {
		return "", err
	}
	switch {
	case len(phones) == 1:
		return phones[0].ID, nil
	case want != "":
		return "", core.Errorf("invalid_request", "phone_id no existe")
	case len(phones) == 0 && len(allowed) > 0:
		return "", core.Errorf("no_phone", "los teléfonos de esta llave están revocados")
	case len(phones) == 0:
		return "", core.Errorf("no_phone", "no hay teléfonos dados de alta")
	}
	return "", core.Errorf("invalid_request", "hay varios teléfonos activos: falta phone_id")
}

type event struct {
	status     core.Status
	err        string
	at         core.Time
	partsSent  *int
	partsTotal *int
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func addEvent(ctx context.Context, tx *sql.Tx, id string, e event, applied bool, now core.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO message_events
		(message_id, status, error, parts_sent, parts_total, applied, at, recorded_at) VALUES (?,?,?,?,?,?,?,?)`,
		id, e.status, nullable(e.err), e.partsSent, e.partsTotal, applied, e.at, now)
	return err
}

// transition registra el evento y, si representa un avance, cambia el estado y
// emite el webhook.
func (s *Store) transition(ctx context.Context, tx *sql.Tx, m *Message, e event) error {
	now := s.now()
	ok := core.CanMove(m.Status, e.status)
	if err := addEvent(ctx, tx, m.ID, e, ok, now); err != nil {
		return err
	}
	if !ok {
		if e.status == core.Sent && m.Status == core.Delivered { // solo completa la fecha
			_, err := tx.ExecContext(ctx, `UPDATE messages SET sent_at = coalesce(sent_at, ?) WHERE id = ?`, e.at, m.ID)
			return err
		}
		return nil
	}
	m.Status, m.Error = e.status, nullable(e.err)
	at := e.at
	var typ string
	switch e.status {
	case core.Dispatched:
		m.DispatchedAt = &at
	case core.Sent:
		m.SentAt, typ = &at, EventSent
	case core.Delivered:
		m.DeliveredAt, typ = &at, EventDelivered
	case core.Failed:
		m.FailedAt, typ = &at, EventFailed
	case core.Expired:
		m.ExpiredAt, typ = &at, EventExpired
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET status = ?, error = ?, dispatched_at = ?, sent_at = ?,
		delivered_at = ?, failed_at = ?, expired_at = ? WHERE id = ?`,
		m.Status, m.Error, m.DispatchedAt, m.SentAt, m.DeliveredAt, m.FailedAt, m.ExpiredAt, m.ID); err != nil {
		return err
	}
	if typ == "" {
		return nil
	}
	data := *m
	data.Content = ""
	return s.emit(ctx, tx, typ, data, nil)
}

// ClaimNext toma el siguiente mensaje que el límite de envío permite despachar.
// Devuelve nil si no hay ninguno. El límite cuenta partes en los últimos 60 s.
func (s *Store) ClaimNext(ctx context.Context, phoneID string, ratePerMin int) (*Message, error) {
	var out *Message
	err := s.tx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		m, err := one(collect(ctx, tx, scanMessage, messageCols+` WHERE status = 'queued' AND phone_id = ? AND expires_at > ?
			ORDER BY created_at, id LIMIT 1`, phoneID, now))
		if err == ErrNotFound {
			return nil
		} else if err != nil {
			return err
		}
		var used int
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(parts), 0) FROM messages WHERE phone_id = ? AND dispatched_at > ?`,
			phoneID, now-60_000).Scan(&used); err != nil {
			return err
		}
		if used > 0 && used+m.Parts > ratePerMin {
			return nil
		}
		if err := s.transition(ctx, tx, &m, event{status: core.Dispatched, at: now}); err != nil {
			return err
		}
		out = &m
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Unacked devuelve los mensajes despachados que el teléfono no ha confirmado.
func (s *Store) Unacked(ctx context.Context, phoneID string) ([]Message, error) {
	return collect(ctx, s.db, scanMessage, messageCols+` WHERE status = 'dispatched' AND phone_id = ? AND acked_at IS NULL
		ORDER BY created_at, id`, phoneID)
}

// CountAttempt suma una entrega al teléfono.
func (s *Store) CountAttempt(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE messages SET attempts = attempts + 1 WHERE id = ?`, id)
	return err
}

// AckMessage registra que el teléfono guardó el mensaje.
func (s *Store) AckMessage(ctx context.Context, phoneID, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE messages SET acked_at = coalesce(acked_at, ?) WHERE id = ? AND phone_id = ?`,
		s.now(), id, phoneID)
	return err
}

// ApplyStatus procesa un status del teléfono. Es idempotente por id y estado.
func (s *Store) ApplyStatus(ctx context.Context, phoneID string, st proto.Status) error {
	if st.Status != core.Sent && st.Status != core.Delivered && st.Status != core.Failed {
		return core.Errorf("invalid_message", "status inválido")
	}
	if st.At <= 0 {
		return core.Errorf("invalid_message", "falta at")
	}
	e := event{status: st.Status, err: st.Error, at: st.At, partsSent: &st.PartsSent, partsTotal: &st.PartsTotal}
	switch {
	case e.status != core.Failed:
		e.err = ""
	case e.err == "expired":
		e.status, e.err = core.Expired, ""
	case e.err == "":
		e.err = "unknown"
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		m, err := one(collect(ctx, tx, scanMessage, messageCols+` WHERE id = ? AND phone_id = ?`, st.ID, phoneID))
		if err == ErrNotFound {
			return core.Errorf("unknown_message", "el mensaje no existe")
		} else if err != nil {
			return err
		}
		var dup bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM message_events WHERE message_id = ? AND status = ?)`,
			st.ID, e.status).Scan(&dup); err != nil || dup {
			return err
		}
		// Un status implica que el teléfono tiene el mensaje, aunque su ack se haya perdido.
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET acked_at = coalesce(acked_at, ?) WHERE id = ?`, s.now(), st.ID); err != nil {
			return err
		}
		return s.transition(ctx, tx, &m, e)
	})
}

// Sweep expira mensajes y, si checkPhones, marca los teléfonos sin heartbeat.
func (s *Store) Sweep(ctx context.Context, checkPhones bool) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		old, err := collect(ctx, tx, scanMessage, messageCols+` WHERE (status = 'queued' AND expires_at <= ?)
			OR (status = 'dispatched' AND dispatched_at <= ?) LIMIT 500`, now, now-core.Time(outcomeTimeout.Milliseconds()))
		if err != nil {
			return err
		}
		for _, m := range old {
			e := event{status: core.Expired, at: now}
			if m.Status == core.Dispatched {
				e = event{status: core.Failed, err: "outcome_unknown", at: now}
			}
			if err := s.transition(ctx, tx, &m, e); err != nil {
				return err
			}
		}
		if !checkPhones {
			return nil
		}
		lost, err := collect(ctx, tx, scanPhone, phoneCols+` WHERE online = 1 AND last_seen < ?`,
			now-core.Time(OfflineAfter.Milliseconds()))
		if err != nil {
			return err
		}
		for _, p := range lost {
			if _, err := tx.ExecContext(ctx, `UPDATE phones SET online = 0 WHERE id = ?`, p.ID); err != nil {
				return err
			}
			if err := s.emitPhone(ctx, tx, EventPhoneOffline, p.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// Event es un cambio de estado de un mensaje. Applied es falso si llegó tarde.
type Event struct {
	Status  core.Status
	Error   *string
	Applied bool
	At      core.Time
}

// MessageEvents devuelve el historial de un mensaje en el orden en que se registró.
func (s *Store) MessageEvents(ctx context.Context, id string) ([]Event, error) {
	return collect(ctx, s.db, func(scan func(...any) error) (e Event, err error) {
		err = scan(&e.Status, &e.Error, &e.Applied, &e.At)
		return e, err
	}, `SELECT status, error, applied, at FROM message_events WHERE message_id = ? ORDER BY id`, id)
}

// resendPrefix forma el request_id de un reenvío, que así no se puede repetir.
const resendPrefix = "resend:"

// ResentAs devuelve el id del mensaje que reenvía a otro, o "" si no se ha reenviado.
func (s *Store) ResentAs(ctx context.Context, m Message) (id string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT id FROM messages WHERE to_number = ? AND request_id = ? ORDER BY id LIMIT 1`,
		m.To, resendPrefix+m.ID).Scan(&id)
	if isNoRows(err) {
		return "", nil
	}
	return id, err
}

// Resend encola una copia de un mensaje que falló o expiró y devuelve la copia.
// Repetirlo devuelve la misma. Si el teléfono original ya no existe, usa el
// único activo con su SIM predeterminada.
func (s *Store) Resend(ctx context.Context, apiKeyID, id string) (Message, error) {
	m, err := s.Message(ctx, id)
	if err != nil {
		return m, err
	}
	if m.Status != core.Failed && m.Status != core.Expired {
		return m, core.Errorf("invalid_request", "solo se puede reenviar un mensaje que falló o expiró")
	}
	if prev, err := s.ResentAs(ctx, m); err != nil {
		return m, err
	} else if prev != "" {
		return s.Message(ctx, prev)
	}
	r := NewMessages{APIKeyID: apiKeyID, RequestID: resendPrefix + m.ID, To: []string{m.To}, Content: m.Content,
		PhoneID: m.PhoneID, SIM: m.SIM}
	if ok, err := s.PhoneActive(ctx, m.PhoneID); err != nil {
		return m, err
	} else if !ok {
		r.PhoneID, r.SIM = "", nil
	}
	acc, rej, err := s.CreateMessages(ctx, r)
	if err != nil {
		return m, err
	}
	if len(rej) > 0 {
		return m, core.Errorf(rej[0].Code, "el número no acepta mensajes")
	}
	return s.Message(ctx, acc[0].ID)
}

// Message busca un mensaje saliente.
func (s *Store) Message(ctx context.Context, id string) (Message, error) {
	return one(collect(ctx, s.db, scanMessage, messageCols+` WHERE id = ?`, id))
}

// Page acota una lista. Before es el cursor: el último elemento ya entregado.
type Page struct {
	Since  core.Time
	Limit  int
	Before *Cursor
}

// Cursor identifica una posición en una lista ordenada por fecha e id.
type Cursor struct {
	At core.Time
	ID string
}

// String codifica el cursor para una URL.
func (c Cursor) String() string {
	return base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, "%d:%s", int64(c.At), c.ID))
}

// ParseCursor lee un cursor codificado con String.
func ParseCursor(v string) (*Cursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(v)
	at, id, ok := strings.Cut(string(b), ":")
	ms, perr := strconv.ParseInt(at, 10, 64)
	if err != nil || !ok || perr != nil {
		return nil, core.Errorf("invalid_request", "cursor inválido")
	}
	return &Cursor{At: core.Time(ms), ID: id}, nil
}

// Cut quita el elemento extra de una lista pedida con limit y devuelve el
// cursor de la siguiente página, o nil si no hay más.
func Cut[T any](list []T, limit int, pos func(T) Cursor) ([]T, *string) {
	if len(list) < limit {
		return list, nil
	}
	list = list[:limit-1]
	s := pos(list[len(list)-1]).String()
	return list, &s
}

func (p Page) args() (since, at core.Time, id string, limit int) {
	at, id = core.Time(1<<62), ""
	if p.Before != nil {
		at, id = p.Before.At, p.Before.ID
	}
	return p.Since, at, id, p.Limit
}

// MessageFilter son los filtros de Messages; los vacíos no filtran.
type MessageFilter struct {
	Status  core.Status
	PhoneID string
	To      string
	Phones  []string // los de la llave; vacío, todos
	Page
}

// Messages lista salientes, del más reciente al más antiguo.
func (s *Store) Messages(ctx context.Context, f MessageFilter) ([]Message, error) {
	since, at, id, limit := f.args()
	return collect(ctx, s.db, scanMessage, messageCols+` WHERE (?1 = '' OR status = ?1) AND (?2 = '' OR phone_id = ?2)
		AND (?3 = '' OR to_number = ?3) AND created_at >= ?4 AND (created_at, id) < (?5, ?6)
		AND (?8 = '' OR phone_id IN (SELECT value FROM json_each(?8)))
		ORDER BY created_at DESC, id DESC LIMIT ?7`, f.Status, f.PhoneID, f.To, since, at, id, limit, scope(f.Phones))
}
