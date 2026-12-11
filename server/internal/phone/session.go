package phone

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/proto"
	"github.com/aprendomx/smsgate/server/internal/store"
)

// session es una conexión lógica con un teléfono, sin importar el transporte:
// el transporte saca mensajes con take y entrega los recibidos a handle.
type session struct {
	hub   *Hub
	phone string
	key   string // clave de long-polling; vacía en WebSocket

	wake   chan struct{} // puede haber mensajes por despachar
	out    chan struct{} // hay mensajes en outbox
	done   chan struct{} // sesión cerrada
	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	closed   bool
	code     websocket.StatusCode
	reason   string
	seq      int64
	outbox   [][]byte
	refs     map[int64]string     // seq de cada send → id del mensaje
	pushed   map[string]time.Time // última entrega de cada mensaje reciente
	polls    int
	lastPoll time.Time
}

func newSession(h *Hub, phoneID, key string) *session {
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{
		hub: h, phone: phoneID, key: key, ctx: ctx, cancel: cancel,
		wake: make(chan struct{}, 1), out: make(chan struct{}, 1), done: make(chan struct{}),
		refs: map[int64]string{}, pushed: map[string]time.Time{}, lastPoll: time.Now(),
	}
	s.push(func(seq int64) any {
		return proto.Config{
			Type: "config", Seq: seq, HeartbeatSec: int(h.opt.Heartbeat.Seconds()), RatePerMin: h.opt.RatePerMin,
			AckTimeoutSec: int(h.opt.AckTimeout.Seconds()), ServerTime: core.FromTime(time.Now()),
		}
	})
	return s
}

// close termina la sesión; solo la primera llamada tiene efecto.
func (s *session) close(code websocket.StatusCode, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed, s.code, s.reason = true, code, reason
	s.hub.wg.Go(func() { s.hub.remove(s) }) // aparte, porque quien llama puede tener hub.mu
	close(s.done)
	s.cancel()
}

func (s *session) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *session) idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.key != "" && s.polls == 0 && time.Since(s.lastPoll) > pollIdle
}

// push numera y encola un mensaje hacia el teléfono.
func (s *session) push(build func(seq int64) any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	b, err := json.Marshal(build(s.seq))
	if err != nil {
		s.hub.log.Error("codificar mensaje", "err", err)
		return
	}
	s.outbox = append(s.outbox, b)
	signal(s.out)
}

// take vacía la cola de salida.
func (s *session) take() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.outbox
	s.outbox = nil
	return o
}

// dispatch entrega los mensajes pendientes mientras la sesión viva.
func (s *session) dispatch() {
	tick := time.NewTicker(tickEvery)
	defer tick.Stop()
	for {
		if err := s.dispatchOnce(); err != nil && s.ctx.Err() == nil {
			s.hub.log.Error("despachar", "phone", s.phone, "err", err)
		}
		select {
		case <-s.done:
			return
		case <-s.wake:
		case <-tick.C:
		}
	}
}

func (s *session) dispatchOnce() error {
	unacked, err := s.hub.store.Unacked(s.ctx, s.phone)
	if err != nil {
		return err
	}
	for _, m := range unacked {
		s.mu.Lock()
		last, ok := s.pushed[m.ID]
		s.mu.Unlock()
		if !ok || time.Since(last) >= s.hub.opt.AckTimeout {
			if err := s.send(m); err != nil {
				return err
			}
		}
	}
	s.mu.Lock()
	for id, at := range s.pushed { // si sigue sin ack, ya tocaba reenviarlo igual
		if time.Since(at) >= s.hub.opt.AckTimeout {
			delete(s.pushed, id)
		}
	}
	s.mu.Unlock()
	for s.ctx.Err() == nil {
		m, err := s.hub.store.ClaimNext(s.ctx, s.phone, s.hub.opt.RatePerMin)
		if err != nil || m == nil {
			return err
		}
		if err := s.send(*m); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) send(m store.Message) error {
	if err := s.hub.store.CountAttempt(s.ctx, m.ID); err != nil {
		return err
	}
	s.push(func(seq int64) any {
		s.refs[seq] = m.ID
		s.pushed[m.ID] = time.Now()
		return proto.Send{Type: "send", Seq: seq, ID: m.ID, To: m.To, Content: m.Content, SIM: m.SIM, ExpiresAt: m.ExpiresAt}
	})
	s.hub.log.Info("mensaje despachado", "phone", s.phone, "message", m.ID, "to", core.MaskNumber(m.To))
	return nil
}

// handle procesa un mensaje del teléfono. Si la base falla no responde, y el
// teléfono lo reenviará.
func (s *session) handle(raw []byte) {
	if s.isClosed() {
		return
	}
	var env struct {
		Type string `json:"type"`
		Seq  int64  `json:"seq"`
		Ref  int64  `json:"ref"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Seq <= 0 {
		s.hub.log.Warn("mensaje ilegible", "phone", s.phone)
		return
	}
	var err error
	switch env.Type {
	case "ack":
		s.mu.Lock()
		id, ok := s.refs[env.Ref]
		delete(s.refs, env.Ref)
		s.mu.Unlock()
		if !ok {
			return
		}
		if err := s.hub.store.AckMessage(s.ctx, s.phone, id); err != nil {
			s.hub.log.Error("registrar ack", "message", id, "err", err)
			return
		}
		return
	case "status":
		var m proto.Status
		if err = decode(raw, &m); err == nil {
			err = s.hub.store.ApplyStatus(s.ctx, s.phone, m)
		}
		if err == nil {
			s.hub.log.Info("estado", "phone", s.phone, "message", m.ID, "status", m.Status, "error", m.Error)
		}
	case "inbound":
		var m proto.Inbound
		if err = decode(raw, &m); err == nil {
			err = s.hub.store.AddInbound(s.ctx, s.phone, m)
		}
		if err == nil {
			s.hub.log.Info("SMS recibido", "phone", s.phone, "from", core.MaskNumber(m.From))
		}
	case "heartbeat":
		var m proto.Heartbeat
		if err = decode(raw, &m); err == nil {
			err = s.hub.store.Heartbeat(s.ctx, s.phone, m)
		}
	default:
		return // tipo desconocido: se ignora por compatibilidad futura
	}

	var ce *core.Error
	switch {
	case err == nil:
		s.push(func(seq int64) any { return proto.Ack{Type: "ack", Seq: seq, Ref: env.Seq} })
	case errors.As(err, &ce) && ce != store.ErrNotFound:
		s.hub.log.Warn("mensaje rechazado", "phone", s.phone, "type", env.Type, "code", ce.Code)
		s.push(func(seq int64) any {
			return proto.Error{Type: "error", Seq: seq, Ref: env.Seq, Code: ce.Code, Message: ce.Msg}
		})
	case s.ctx.Err() == nil:
		s.hub.log.Error("procesar mensaje", "phone", s.phone, "type", env.Type, "err", err)
	}
}

func decode(raw []byte, v any) error {
	if err := json.Unmarshal(raw, v); err != nil {
		return core.Errorf("invalid_message", "campos inválidos")
	}
	return nil
}
