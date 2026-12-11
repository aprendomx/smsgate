package phone

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/httpx"
	"github.com/aprendomx/smsgate/server/internal/proto"
)

const (
	writeTimeout = 10 * time.Second
	maxPollBody  = 256 << 10
)

// ServeWS atiende GET /v1/phone/ws.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	p, ok := h.auth.Phone(w, r)
	if !ok {
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{proto.Subprotocol}})
	if err != nil {
		return // Accept ya respondió
	}
	c.SetReadLimit(proto.MaxFrame)
	s := h.open(p.ID, "")
	if s == nil {
		_ = c.Close(websocket.StatusGoingAway, "servidor detenido")
		return
	}
	defer h.wg.Done()
	// Pudo revocarse entre la autenticación y el registro de la sesión.
	if ok, err := h.store.PhoneActive(r.Context(), p.ID); err == nil && !ok {
		s.close(proto.CloseRevoked, "revocado")
	}
	// El contexto de lectura es propio: cancelar el de la sesión cortaría la
	// conexión antes de enviar el código de cierre.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		h.writeWS(ctx, c, s)
	}()
	go h.pingWS(s, c)
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			break
		}
		if typ == websocket.MessageText {
			s.handle(data)
		}
	}
	s.close(websocket.StatusNormalClosure, "")
	<-finished
}

func (h *Hub) writeWS(ctx context.Context, c *websocket.Conn, s *session) {
	for {
		select {
		case <-s.done:
			_ = c.Close(s.code, s.reason)
			return
		case <-s.out:
		}
		for _, b := range s.take() {
			wctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := c.Write(wctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				_ = c.CloseNow()
				return
			}
		}
	}
}

func (h *Hub) pingWS(s *session, c *websocket.Conn) {
	t := time.NewTicker(h.opt.Ping)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
		}
		ctx, cancel := context.WithTimeout(s.ctx, h.opt.Ping)
		err := c.Ping(ctx)
		cancel()
		if err != nil {
			if s.ctx.Err() == nil {
				_ = c.CloseNow()
			}
			return
		}
	}
}

// ServePoll atiende POST /v1/phone/poll.
func (h *Hub) ServePoll(w http.ResponseWriter, r *http.Request) {
	p, ok := h.auth.Phone(w, r)
	if !ok {
		return
	}
	var req struct {
		Session  string            `json:"session"`
		WaitSec  int               `json:"wait_sec"`
		Messages []json.RawMessage `json:"messages"`
	}
	if err := httpx.ReadJSON(w, r, maxPollBody, &req); err != nil {
		httpx.WriteError(w, h.log, err)
		return
	}
	if len(req.Session) < 8 || len(req.Session) > 64 || req.WaitSec < 0 {
		httpx.WriteError(w, h.log, core.Errorf("invalid_request", "session o wait_sec inválidos"))
		return
	}
	replaced := core.Errorf("session_replaced", "la sesión fue reemplazada")
	s := h.openPoll(p.ID, req.Session)
	if s == nil || !s.beginPoll() {
		httpx.WriteError(w, h.log, replaced)
		return
	}
	defer s.endPoll()
	for _, m := range req.Messages {
		s.handle(m)
	}
	wait := time.NewTimer(time.Duration(min(req.WaitSec, proto.MaxPollWaitSec)) * time.Second)
	defer wait.Stop()
	out := s.take()
	for waiting := true; waiting && len(out) == 0; {
		select {
		case <-s.out:
		case <-s.done:
			httpx.WriteError(w, h.log, replaced)
			return
		case <-wait.C:
			waiting = false
		case <-r.Context().Done():
			return
		}
		out = s.take()
	}
	msgs := make([]json.RawMessage, len(out))
	for i, b := range out {
		msgs[i] = b
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"messages": msgs})
}

func (s *session) beginPoll() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.polls++
	return true
}

func (s *session) endPoll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.polls--
	s.lastPoll = time.Now()
}
