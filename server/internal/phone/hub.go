// Package phone mantiene la conexión con los teléfonos según docs/protocol.md.
package phone

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/aprendomx/smsgate/server/internal/httpx"
	"github.com/aprendomx/smsgate/server/internal/proto"
	"github.com/aprendomx/smsgate/server/internal/store"
)

// Options ajusta los tiempos del protocolo; los ceros toman el valor por defecto.
type Options struct {
	RatePerMin int
	Heartbeat  time.Duration
	AckTimeout time.Duration
	Ping       time.Duration
}

const (
	tickEvery   = time.Second
	sweepEvery  = 5 * time.Second
	pollIdle    = time.Minute // sin peticiones de long-polling, la sesión termina
	retiredKeys = 8
)

// Hub administra una sesión por teléfono.
type Hub struct {
	store *store.Store
	auth  *httpx.Auth
	log   *slog.Logger
	opt   Options
	wg    sync.WaitGroup

	mu       sync.Mutex
	stopped  bool
	sessions map[string]*session
	retired  map[string][]string // claves de long-polling ya reemplazadas
}

// NewHub crea un Hub.
func NewHub(st *store.Store, auth *httpx.Auth, log *slog.Logger, opt Options) *Hub {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&opt.Heartbeat, 30*time.Second)
	def(&opt.AckTimeout, 15*time.Second)
	def(&opt.Ping, 20*time.Second)
	if opt.RatePerMin <= 0 {
		opt.RatePerMin = 10
	}
	return &Hub{store: st, auth: auth, log: log, opt: opt, sessions: map[string]*session{}, retired: map[string][]string{}}
}

// Run hace las tareas periódicas hasta que termine ctx y cierra las sesiones.
func (h *Hub) Run(ctx context.Context) {
	start, lastSweep := time.Now(), time.Time{}
	version := int64(-1)
	tick := time.NewTicker(tickEvery)
	defer tick.Stop()
	for {
		// El CLI es otro proceso: sus cambios se detectan con data_version.
		if v, err := h.store.DataVersion(ctx); err == nil && v != version {
			version = v
			h.closeRevoked(ctx)
			h.WakeAll()
		}
		if time.Since(lastSweep) >= sweepEvery {
			lastSweep = time.Now()
			// Al arrancar se da margen para que los teléfonos se reconecten.
			if err := h.store.Sweep(ctx, time.Since(start) > store.OfflineAfter); err != nil && ctx.Err() == nil {
				h.log.Error("tareas periódicas", "err", err)
			}
		}
		h.closeIdle()
		select {
		case <-ctx.Done():
			h.stop()
			return
		case <-tick.C:
		}
	}
}

func (h *Hub) stop() {
	h.mu.Lock()
	h.stopped = true
	all := h.snapshot()
	h.mu.Unlock()
	for _, s := range all {
		s.close(websocket.StatusGoingAway, "servidor detenido")
	}
	h.wg.Wait()
}

func (h *Hub) snapshot() []*session {
	out := make([]*session, 0, len(h.sessions))
	for _, s := range h.sessions {
		out = append(out, s)
	}
	return out
}

func (h *Hub) all() []*session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.snapshot()
}

// Wake avisa que hay mensajes nuevos para un teléfono.
func (h *Hub) Wake(phoneID string) {
	h.mu.Lock()
	s := h.sessions[phoneID]
	h.mu.Unlock()
	if s != nil {
		signal(s.wake)
	}
}

// WakeAll avisa a todas las sesiones.
func (h *Hub) WakeAll() {
	for _, s := range h.all() {
		signal(s.wake)
	}
}

// Disconnect cierra la sesión de un teléfono cuyo token ya no sirve.
func (h *Hub) Disconnect(phoneID, reason string) {
	h.mu.Lock()
	s := h.sessions[phoneID]
	h.mu.Unlock()
	if s != nil {
		h.log.Info("teléfono desconectado", "phone", phoneID, "reason", reason)
		s.close(proto.CloseRevoked, reason)
	}
}

func (h *Hub) closeRevoked(ctx context.Context) {
	for _, s := range h.all() {
		if ok, err := h.store.PhoneActive(ctx, s.phone); err == nil && !ok {
			h.log.Info("teléfono revocado", "phone", s.phone)
			s.close(proto.CloseRevoked, "revocado")
		}
	}
}

func (h *Hub) closeIdle() {
	for _, s := range h.all() {
		if s.idle() {
			s.close(websocket.StatusNormalClosure, "inactiva")
		}
	}
}

// open crea la sesión de un teléfono y reemplaza a la anterior. key identifica
// una sesión de long-polling; vacía para WebSocket. Devuelve nil si el servidor
// se está deteniendo.
func (h *Hub) open(phoneID, key string) *session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.openLocked(phoneID, key)
}

func (h *Hub) openLocked(phoneID, key string) *session {
	if h.stopped {
		return nil
	}
	old := h.sessions[phoneID]
	if old != nil && old.key != "" {
		r := append(h.retired[phoneID], old.key)
		h.retired[phoneID] = r[max(0, len(r)-retiredKeys):]
	}
	s := newSession(h, phoneID, key)
	h.sessions[phoneID] = s
	if old != nil {
		old.close(proto.CloseReplaced, "reemplazada")
	}
	h.wg.Go(s.dispatch)
	if key == "" {
		h.wg.Add(1) // ServeWS avisa cuando terminó de cerrar la conexión
	}
	h.log.Info("teléfono conectado", "phone", phoneID, "polling", key != "")
	return s
}

// openPoll devuelve la sesión de long-polling con esa clave, o nil si ya fue reemplazada.
func (h *Hub) openPoll(phoneID, key string) *session {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.sessions[phoneID]; s != nil && s.key == key && !s.isClosed() {
		return s
	}
	if slices.Contains(h.retired[phoneID], key) {
		return nil
	}
	return h.openLocked(phoneID, key)
}

func (h *Hub) remove(s *session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sessions[s.phone] == s {
		delete(h.sessions, s.phone)
		h.log.Info("teléfono desconectado", "phone", s.phone)
	}
}

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}
