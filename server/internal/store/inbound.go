package store

import (
	"context"
	"database/sql"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/proto"
)

// Inbound es un SMS recibido.
type Inbound struct {
	ID         string    `json:"id"`
	PhoneID    string    `json:"phone_id"`
	SIM        *int      `json:"sim"`
	From       string    `json:"from"`
	Content    *string   `json:"content,omitempty"` // nil solo en webhooks con --no-content
	ReceivedAt core.Time `json:"received_at"`
	InReplyTo  *string   `json:"in_reply_to"`
	OptOut     bool      `json:"opt_out"`
}

const inboundCols = `SELECT id, phone_id, sim, from_number, content, received_at, in_reply_to, opt_out FROM inbound_messages`

func scanInbound(scan func(...any) error) (m Inbound, err error) {
	err = scan(&m.ID, &m.PhoneID, &m.SIM, &m.From, &m.Content, &m.ReceivedAt, &m.InReplyTo, &m.OptOut)
	return m, err
}

// AddInbound guarda un SMS recibido; si ya existía no hace nada.
func (s *Store) AddInbound(ctx context.Context, phoneID string, in proto.Inbound) error {
	if in.ID == "" || len(in.ID) > 128 || in.From == "" || in.At <= 0 {
		return core.Errorf("invalid_message", "faltan id, from o at")
	}
	m := Inbound{ID: in.ID, PhoneID: phoneID, SIM: in.SIM, From: in.From, Content: &in.Content, ReceivedAt: in.At}
	number, numErr := core.NormalizeNumber(in.From)
	if numErr == nil {
		m.From = number
		m.OptOut = core.IsOptOut(in.Content, s.opt.OptOutKeywords)
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var dup bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM inbound_messages WHERE id = ?)`, m.ID).Scan(&dup); err != nil || dup {
			return err
		}
		if numErr == nil {
			var ref string
			err := tx.QueryRowContext(ctx, `SELECT id FROM messages WHERE to_number = ? AND dispatched_at BETWEEN ? AND ?
				AND status IN ('dispatched','sent','delivered') ORDER BY dispatched_at DESC, id DESC LIMIT 1`, number,
				in.At-core.Time(replyWindow.Milliseconds()), in.At+core.Time(replySkew.Milliseconds())).Scan(&ref)
			if err == nil {
				m.InReplyTo = &ref
			} else if !isNoRows(err) {
				return err
			}
		}
		now := s.now()
		if _, err := tx.ExecContext(ctx, `INSERT INTO inbound_messages
			(id, phone_id, sim, from_number, content, received_at, created_at, in_reply_to, opt_out) VALUES (?,?,?,?,?,?,?,?,?)`,
			m.ID, m.PhoneID, m.SIM, m.From, m.Content, m.ReceivedAt, now, m.InReplyTo, m.OptOut); err != nil {
			return err
		}
		if m.OptOut {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO opt_outs (number, inbound_id, created_at) VALUES (?,?,?)`,
				number, m.ID, now); err != nil {
				return err
			}
			queued, err := collect(ctx, tx, scanMessage, messageCols+` WHERE status = 'queued' AND to_number = ?`, number)
			if err != nil {
				return err
			}
			for _, q := range queued {
				if err := s.transition(ctx, tx, &q, event{status: core.Failed, err: "opted_out", at: now}); err != nil {
					return err
				}
			}
		}
		redacted := m
		redacted.Content = nil
		return s.emit(ctx, tx, EventReceived, m, redacted)
	})
}

// InboundByID busca un SMS recibido.
func (s *Store) InboundByID(ctx context.Context, id string) (Inbound, error) {
	return one(collect(ctx, s.db, scanInbound, inboundCols+` WHERE id = ?`, id))
}

// InboundList lista los recibidos por phones (vacío, todos), del más reciente al más antiguo.
func (s *Store) InboundList(ctx context.Context, from string, phones []string, p Page) ([]Inbound, error) {
	since, at, id, limit := p.args()
	return collect(ctx, s.db, scanInbound, inboundCols+` WHERE (?1 = '' OR from_number = ?1) AND received_at >= ?2
		AND (received_at, id) < (?3, ?4) AND (?6 = '' OR phone_id IN (SELECT value FROM json_each(?6)))
		ORDER BY received_at DESC, id DESC LIMIT ?5`, from, since, at, id, limit, scope(phones))
}

// Item es un mensaje de una conversación.
type Item struct {
	Direction string       `json:"direction"`
	ID        string       `json:"id"`
	Content   string       `json:"content"`
	Status    *core.Status `json:"status,omitempty"`
	At        core.Time    `json:"at"`
	PhoneID   string       `json:"phone_id"`
}

// Conversation devuelve los mensajes con un número que pasaron por phones
// (vacío, todos), del más reciente al más antiguo.
func (s *Store) Conversation(ctx context.Context, number string, phones []string, p Page) ([]Item, error) {
	_, at, id, limit := p.args()
	return collect(ctx, s.db, func(scan func(...any) error) (i Item, err error) {
		err = scan(&i.Direction, &i.ID, &i.Content, &i.Status, &i.At, &i.PhoneID)
		return i, err
	}, `SELECT * FROM (
			SELECT 'outbound', id, content, status, created_at AS at, phone_id FROM messages WHERE to_number = ?1
			UNION ALL
			SELECT 'inbound', id, content, NULL, received_at, phone_id FROM inbound_messages WHERE from_number = ?1
		) WHERE (at, id) < (?2, ?3) AND (?5 = '' OR phone_id IN (SELECT value FROM json_each(?5)))
		ORDER BY at DESC, id DESC LIMIT ?4`, number, at, id, limit, scope(phones))
}

// Thread resume la conversación con un número.
type Thread struct {
	Number string
	Count  int
	Last   Item
}

// Threads lista las conversaciones, de la más reciente a la más antigua.
// El ID del cursor es el número.
func (s *Store) Threads(ctx context.Context, p Page) ([]Thread, error) {
	_, at, number, limit := p.args()
	list, err := collect(ctx, s.db, func(scan func(...any) error) (t Thread, err error) {
		err = scan(&t.Number, &t.Last.At, &t.Count)
		return t, err
	}, `SELECT number, max(at) AS last, sum(n) FROM (
			SELECT to_number AS number, max(created_at) AS at, count(*) AS n FROM messages GROUP BY to_number
			UNION ALL
			SELECT from_number, max(received_at), count(*) FROM inbound_messages GROUP BY from_number
		) GROUP BY number HAVING (last, number) < (?, ?) ORDER BY last DESC, number DESC LIMIT ?`, at, number, limit)
	if err != nil {
		return nil, err
	}
	for i := range list {
		items, err := s.Conversation(ctx, list[i].Number, nil, Page{Limit: 1})
		if err != nil {
			return nil, err
		}
		if len(items) > 0 {
			list[i].Last = items[0]
		}
	}
	return list, nil
}

// OptOut es un número dado de baja.
type OptOut struct {
	Number    string
	CreatedAt core.Time
}

func (s *Store) optedOut(ctx context.Context, tx *sql.Tx, number string) (out bool, err error) {
	if len(s.opt.OptOutKeywords) == 0 {
		return false, nil
	}
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM opt_outs WHERE number = ?)`, number).Scan(&out)
	return out, err
}

// IsOptedOut indica si se rechazarían los envíos a un número.
func (s *Store) IsOptedOut(ctx context.Context, number string) (out bool, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		out, err = s.optedOut(ctx, tx, number)
		return err
	})
	return out, err
}

// OptOuts lista los números dados de baja.
func (s *Store) OptOuts(ctx context.Context) ([]OptOut, error) {
	return collect(ctx, s.db, func(scan func(...any) error) (o OptOut, err error) {
		err = scan(&o.Number, &o.CreatedAt)
		return o, err
	}, `SELECT number, created_at FROM opt_outs ORDER BY created_at`)
}

// RemoveOptOut vuelve a permitir los envíos a un número.
func (s *Store) RemoveOptOut(ctx context.Context, number string) error {
	n, err := core.NormalizeNumber(number)
	if err != nil {
		return err
	}
	return affected(s.db.ExecContext(ctx, `DELETE FROM opt_outs WHERE number = ?`, n))
}
