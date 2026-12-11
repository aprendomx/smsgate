// Package store guarda todo el estado del servidor en SQLite. Las reglas que
// deben ser atómicas (estados, opt-outs, eventos de webhook) viven aquí.
package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	_ "modernc.org/sqlite" // driver de SQLite

	"github.com/aprendomx/smsgate/server/internal/core"
)

//go:embed migrations/*.sql
var migrations embed.FS

// ErrNotFound indica que el registro no existe.
var ErrNotFound = core.Errorf("not_found", "no existe")

// Options ajusta el comportamiento del Store.
type Options struct {
	MessageTTL     time.Duration // vigencia de un mensaje sin despachar
	OptOutKeywords []string      // vacío desactiva las bajas
	Now            func() time.Time
}

// Store es el acceso a la base de datos. Usa una sola conexión: dentro de una
// transacción solo se debe consultar a través de ella.
type Store struct {
	db  *sql.DB
	opt Options
}

// Open abre la base, la crea si no existe y aplica las migraciones pendientes.
func Open(ctx context.Context, path string, opt Options) (*Store, error) {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.MessageTTL <= 0 {
		opt.MessageTTL = 24 * time.Hour
	}
	// Se crea antes que SQLite para que nadie más pueda leerla.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("abrir base: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	// synchronous=FULL: un ack al teléfono implica que el dato ya está en disco.
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() +
		"?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(FULL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(0)
	s := &Store{db: db, opt: opt}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrar base: %w", err)
	}
	return s, nil
}

// Close cierra la base.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) now() core.Time { return core.FromTime(s.opt.Now()) }

func newID() string { return ulid.Make().String() }

func (s *Store) migrate(ctx context.Context) error {
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var v int
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil {
			return err
		}
		if v > len(files) {
			return fmt.Errorf("la base (versión %d) es más nueva que este binario (%d)", v, len(files))
		}
		for i := v; i < len(files); i++ {
			b, err := migrations.ReadFile("migrations/" + files[i].Name())
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, string(b)); err != nil {
				return fmt.Errorf("%s: %w", files[i].Name(), err)
			}
		}
		_, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, len(files)))
		return err
	})
}

// SchemaVersion devuelve la versión del esquema.
func (s *Store) SchemaVersion(ctx context.Context) (v int, err error) {
	err = s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v)
	return v, err
}

// DataVersion cambia cuando otro proceso (el CLI) modifica la base.
func (s *Store) DataVersion(ctx context.Context) (v int64, err error) {
	err = s.db.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&v)
	return v, err
}

func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// collect lee todas las filas antes de devolver, para liberar la conexión.
func collect[T any](ctx context.Context, q queryer, scan func(func(...any) error) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func one[T any](list []T, err error) (T, error) {
	var zero T
	if err != nil {
		return zero, err
	}
	if len(list) == 0 {
		return zero, ErrNotFound
	}
	return list[0], nil
}

func affected(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Eventos de webhook.
const (
	EventSent         = "message.sent"
	EventDelivered    = "message.delivered"
	EventFailed       = "message.failed"
	EventExpired      = "message.expired"
	EventReceived     = "message.received"
	EventPhoneOnline  = "phone.online"
	EventPhoneOffline = "phone.offline"
)

// Events lista los eventos a los que se puede suscribir un webhook.
var Events = []string{EventSent, EventDelivered, EventFailed, EventExpired, EventReceived, EventPhoneOnline, EventPhoneOffline}

// EventBody arma el JSON de un evento.
func EventBody(typ string, at core.Time, data any) ([]byte, error) {
	return json.Marshal(struct {
		ID        string    `json:"id"`
		Type      string    `json:"type"`
		CreatedAt core.Time `json:"created_at"`
		Data      any       `json:"data"`
	}{newID(), typ, at, data})
}

// emit encola un evento para cada webhook suscrito, en la misma transacción que
// lo originó. redacted es la versión sin contenido; nil si no hay diferencia.
func (s *Store) emit(ctx context.Context, tx *sql.Tx, typ string, data, redacted any) error {
	hooks, err := collect(ctx, tx, scanWebhook, webhookCols+` WHERE active = 1`)
	if err != nil {
		return err
	}
	now := s.now()
	for _, h := range hooks {
		if !slices.Contains(h.Events, typ) {
			continue
		}
		d := data
		if h.NoContent && redacted != nil {
			d = redacted
		}
		body, err := EventBody(typ, now, d)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO webhook_deliveries
			(id, webhook_id, event_type, body, next_attempt_at, created_at) VALUES (?,?,?,?,?,?)`,
			newID(), h.ID, typ, body, now, now); err != nil {
			return err
		}
	}
	return nil
}

func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }
