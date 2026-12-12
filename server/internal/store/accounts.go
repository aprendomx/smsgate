package store

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/proto"
)

// OfflineAfter es el tiempo sin heartbeat tras el cual un teléfono está offline.
const OfflineAfter = 2 * time.Minute

// Phone es un teléfono dado de alta.
type Phone struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Number     *string         `json:"number"`
	Online     bool            `json:"online"`
	LastSeen   *core.Time      `json:"last_seen"`
	AppVersion string          `json:"app_version"`
	Battery    *int            `json:"battery"`
	Charging   bool            `json:"charging"`
	Signal     *int            `json:"signal"`
	Network    string          `json:"network"`
	SIMs       json.RawMessage `json:"sims"`
	CreatedAt  core.Time       `json:"-"`
	RevokedAt  *core.Time      `json:"-"`
	hash       []byte
}

const phoneCols = `SELECT id, name, number, online, last_seen, app_version, battery, charging,
	signal, network, sims, created_at, revoked_at, token_hash FROM phones`

func scanPhone(scan func(...any) error) (p Phone, err error) {
	var sims string
	err = scan(&p.ID, &p.Name, &p.Number, &p.Online, &p.LastSeen, &p.AppVersion, &p.Battery, &p.Charging,
		&p.Signal, &p.Network, &sims, &p.CreatedAt, &p.RevokedAt, &p.hash)
	p.SIMs = json.RawMessage(sims)
	return p, err
}

// AddPhone da de alta un teléfono y devuelve su token, que no se puede recuperar después.
func (s *Store) AddPhone(ctx context.Context, name, number string) (id, token string, err error) {
	if strings.TrimSpace(name) == "" {
		return "", "", core.Errorf("invalid_request", "falta el nombre")
	}
	var num *string
	if number != "" {
		n, err := core.NormalizeNumber(number)
		if err != nil {
			return "", "", err
		}
		num = &n
	}
	id, token = newID(), core.NewToken(core.PhoneTokenPrefix)
	_, err = s.db.ExecContext(ctx, `INSERT INTO phones (id, name, number, token_hash, created_at) VALUES (?,?,?,?,?)`,
		id, name, num, core.HashToken(token), s.now())
	return id, token, err
}

// RotatePhoneToken da un token nuevo a un teléfono activo; el anterior deja de
// servir. Conserva el id, los mensajes y las llaves asociadas.
func (s *Store) RotatePhoneToken(ctx context.Context, id string) (token string, err error) {
	token = core.NewToken(core.PhoneTokenPrefix)
	err = affected(s.db.ExecContext(ctx, `UPDATE phones SET token_hash = ?, online = 0 WHERE id = ? AND revoked_at IS NULL`,
		core.HashToken(token), id))
	if err != nil {
		return "", err
	}
	return token, nil
}

// Phones lista los teléfonos activos, o también los revocados.
func (s *Store) Phones(ctx context.Context, withRevoked bool) ([]Phone, error) {
	return collect(ctx, s.db, scanPhone, phoneCols+` WHERE revoked_at IS NULL OR ? ORDER BY id`, withRevoked)
}

// PhoneByToken busca un teléfono activo por su token.
func (s *Store) PhoneByToken(ctx context.Context, token string) (Phone, error) {
	h := core.HashToken(token)
	p, err := one(collect(ctx, s.db, scanPhone, phoneCols+` WHERE token_hash = ? AND revoked_at IS NULL`, h))
	if err == nil && subtle.ConstantTimeCompare(h, p.hash) != 1 {
		return Phone{}, ErrNotFound
	}
	return p, err
}

// PhoneActive indica si el teléfono existe y no está revocado.
func (s *Store) PhoneActive(ctx context.Context, id string) (ok bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM phones WHERE id = ? AND revoked_at IS NULL)`, id).Scan(&ok)
	return ok, err
}

// PhonesOnline cuenta los teléfonos en línea.
func (s *Store) PhonesOnline(ctx context.Context) (n int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM phones WHERE online = 1 AND revoked_at IS NULL`).Scan(&n)
	return n, err
}

// RevokePhone invalida el token y cierra los mensajes pendientes del teléfono.
func (s *Store) RevokePhone(ctx context.Context, id string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		if err := affected(tx.ExecContext(ctx,
			`UPDATE phones SET revoked_at = ?, online = 0 WHERE id = ? AND revoked_at IS NULL`, now, id)); err != nil {
			return err
		}
		open, err := collect(ctx, tx, scanMessage, messageCols+` WHERE phone_id = ? AND status IN ('queued','dispatched')`, id)
		if err != nil {
			return err
		}
		for _, m := range open {
			code := "phone_revoked"
			if m.Status == core.Dispatched {
				code = "outcome_unknown"
			}
			if err := s.transition(ctx, tx, &m, event{status: core.Failed, err: code, at: now}); err != nil {
				return err
			}
		}
		return nil
	})
}

type phoneEvent struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	LastSeen *core.Time `json:"last_seen"`
	Battery  *int       `json:"battery"`
	Charging bool       `json:"charging"`
}

func (s *Store) emitPhone(ctx context.Context, tx *sql.Tx, typ, id string) error {
	p, err := one(collect(ctx, tx, scanPhone, phoneCols+` WHERE id = ?`, id))
	if err != nil {
		return err
	}
	return s.emit(ctx, tx, typ, phoneEvent{p.ID, p.Name, p.LastSeen, p.Battery, p.Charging}, nil)
}

// Heartbeat registra el estado del teléfono y avisa si volvió a estar en línea.
func (s *Store) Heartbeat(ctx context.Context, phoneID string, h proto.Heartbeat) error {
	if h.SIMs == nil {
		h.SIMs = []proto.SIM{}
	}
	sims, err := json.Marshal(h.SIMs)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var was bool
		err := tx.QueryRowContext(ctx, `SELECT online FROM phones WHERE id = ? AND revoked_at IS NULL`, phoneID).Scan(&was)
		if isNoRows(err) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE phones SET online = 1, last_seen = ?, app_version = ?, battery = ?,
			charging = ?, signal = ?, network = ?, sims = ? WHERE id = ?`,
			s.now(), h.AppVersion, h.Battery, h.Charging, h.Signal, h.Network, string(sims), phoneID); err != nil {
			return err
		}
		if was {
			return nil
		}
		return s.emitPhone(ctx, tx, EventPhoneOnline, phoneID)
	})
}

// Permisos de las API keys.
const (
	PermSend  = "send"
	PermRead  = "read"
	PermAdmin = "admin"
)

// APIKey es una llave de la API pública.
type APIKey struct {
	ID        string
	Name      string
	Perms     []string
	Phones    []string // teléfonos a los que se limita; vacío, todos
	CreatedAt core.Time
	LastUsed  *core.Time
	RevokedAt *core.Time
	hash      []byte
}

// Can indica si la llave tiene un permiso; admin los incluye todos.
func (k APIKey) Can(perm string) bool {
	return slices.Contains(k.Perms, perm) || slices.Contains(k.Perms, PermAdmin)
}

// Sees indica si la llave puede ver lo que pasa por un teléfono.
func (k APIKey) Sees(phoneID string) bool {
	return len(k.Phones) == 0 || slices.Contains(k.Phones, phoneID)
}

const apiKeyCols = `SELECT id, name, perms, created_at, last_used, revoked_at, hash,
	coalesce((SELECT group_concat(phone_id) FROM api_key_phones p WHERE p.api_key_id = api_keys.id), '') FROM api_keys`

func scanAPIKey(scan func(...any) error) (k APIKey, err error) {
	var perms, phones string
	err = scan(&k.ID, &k.Name, &perms, &k.CreatedAt, &k.LastUsed, &k.RevokedAt, &k.hash, &phones)
	k.Perms, k.Phones = splitList(perms), splitList(phones)
	slices.Sort(k.Phones)
	return k, err
}

// scope convierte una lista de teléfonos en el arreglo JSON que reciben los
// filtros SQL con json_each; la lista vacía da "", que no filtra.
func scope(phones []string) string {
	if len(phones) == 0 {
		return ""
	}
	b, _ := json.Marshal(phones)
	return string(b)
}

// setKeyAccess valida y guarda los permisos y teléfonos de una llave.
func setKeyAccess(ctx context.Context, tx *sql.Tx, id, perms string, phones []string) error {
	list := splitList(perms)
	if len(list) == 0 {
		return core.Errorf("invalid_request", "elige al menos un permiso")
	}
	for _, p := range list {
		if p != PermSend && p != PermRead && p != PermAdmin {
			return core.Errorf("invalid_request", "permiso desconocido: %s", p)
		}
	}
	slices.Sort(list)
	phones = slices.Compact(slices.Sorted(slices.Values(slices.DeleteFunc(slices.Clone(phones), func(p string) bool {
		return strings.TrimSpace(p) == ""
	}))))
	if slices.Contains(list, PermAdmin) && len(phones) > 0 {
		return core.Errorf("invalid_request", "una llave admin ve todos los teléfonos: quita admin o los teléfonos")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE api_keys SET perms = ? WHERE id = ?`, strings.Join(list, ","), id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM api_key_phones WHERE api_key_id = ?`, id); err != nil {
		return err
	}
	for _, ph := range phones {
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM phones WHERE id = ? AND revoked_at IS NULL)`, ph).Scan(&ok); err != nil {
			return err
		} else if !ok {
			return core.Errorf("invalid_request", "el teléfono %s no existe o está revocado", ph)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO api_key_phones (api_key_id, phone_id) VALUES (?,?)`, id, ph); err != nil {
			return err
		}
	}
	return nil
}

// AddAPIKey crea una llave; su valor no se puede recuperar después. Con
// teléfonos, la llave solo envía por ellos y solo ve lo suyo.
func (s *Store) AddAPIKey(ctx context.Context, name, perms string, phones ...string) (id, key string, err error) {
	if name = strings.TrimSpace(name); name == "" {
		return "", "", core.Errorf("invalid_request", "falta el nombre")
	}
	id, key = newID(), core.NewToken(core.APIKeyPrefix)
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO api_keys (id, name, hash, perms, created_at) VALUES (?,?,?,'',?)`,
			id, name, core.HashToken(key), s.now()); err != nil {
			return err
		}
		return setKeyAccess(ctx, tx, id, perms, phones)
	})
	if err != nil {
		return "", "", err
	}
	return id, key, nil
}

// UpdateAPIKey cambia los permisos y teléfonos de una llave activa.
func (s *Store) UpdateAPIKey(ctx context.Context, id, perms string, phones []string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM api_keys WHERE id = ? AND revoked_at IS NULL)`, id).Scan(&ok); err != nil {
			return err
		} else if !ok {
			return ErrNotFound
		}
		return setKeyAccess(ctx, tx, id, perms, phones)
	})
}

// APIKey busca una llave por id, aunque esté revocada.
func (s *Store) APIKey(ctx context.Context, id string) (APIKey, error) {
	return one(collect(ctx, s.db, scanAPIKey, apiKeyCols+` WHERE id = ?`, id))
}

// APIKeys lista todas las llaves.
func (s *Store) APIKeys(ctx context.Context) ([]APIKey, error) {
	return collect(ctx, s.db, scanAPIKey, apiKeyCols+` ORDER BY id`)
}

// APIKeyByToken busca una llave activa y actualiza last_used, una vez por minuto como máximo.
func (s *Store) APIKeyByToken(ctx context.Context, token string) (APIKey, error) {
	h := core.HashToken(token)
	k, err := one(collect(ctx, s.db, scanAPIKey, apiKeyCols+` WHERE hash = ? AND revoked_at IS NULL`, h))
	if err != nil {
		return APIKey{}, err
	}
	if subtle.ConstantTimeCompare(h, k.hash) != 1 {
		return APIKey{}, ErrNotFound
	}
	now := s.now()
	if k.LastUsed == nil || now-*k.LastUsed >= 60_000 {
		_, err = s.db.ExecContext(ctx, `UPDATE api_keys SET last_used = ? WHERE id = ?`, now, k.ID)
	}
	return k, err
}

// APIKeyIsAdmin indica si la llave existe, no está revocada y tiene el permiso admin.
func (s *Store) APIKeyIsAdmin(ctx context.Context, id string) (bool, error) {
	k, err := s.APIKey(ctx, id)
	if err == ErrNotFound {
		return false, nil
	}
	return err == nil && k.RevokedAt == nil && slices.Contains(k.Perms, PermAdmin), err
}

// RevokeAPIKey invalida una llave.
func (s *Store) RevokeAPIKey(ctx context.Context, id string) error {
	return affected(s.db.ExecContext(ctx, `UPDATE api_keys SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, s.now(), id))
}
