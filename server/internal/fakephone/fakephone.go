// Package fakephone simula un teléfono que habla docs/protocol.md. No envía SMS
// reales; sirve para probar el servidor.
package fakephone

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/proto"
)

// Marcas que cambian el resultado simulado de un SMS si aparecen en su texto.
const (
	MarkFail      = "#fail"  // el envío falla
	MarkNoReceipt = "#nodlr" // nunca llega el acuse de entrega
)

// Options configura la simulación.
type Options struct {
	URL        string // https://sms.example.com
	Token      string
	Polling    bool          // usa long-polling en lugar de WebSocket
	Reorder    bool          // reporta delivered antes que sent
	AckTimeout time.Duration // 0: el que indique el servidor
	Log        func(format string, args ...any)
}

type pending struct {
	key   string
	build func(seq int64) any
	last  time.Time
}

// Phone es el teléfono simulado. Conserva su cola entre conexiones, como lo
// haría Room.
type Phone struct {
	opt Options

	mu         sync.Mutex
	smsSent    map[string]int      // veces que "salió" cada SMS
	statuses   map[string][]func() // reencola los estados de un mensaje
	queue      []*pending          // status e inbound sin ack
	dropAcks   int
	heartbeat  time.Duration
	ackTimeout time.Duration
	conn       *websocket.Conn
	wake       chan struct{}
}

// New crea un teléfono simulado.
func New(opt Options) *Phone {
	if opt.Log == nil {
		opt.Log = func(string, ...any) {}
	}
	p := &Phone{
		opt: opt, smsSent: map[string]int{}, statuses: map[string][]func(){},
		heartbeat: 30 * time.Second, ackTimeout: 15 * time.Second, wake: make(chan struct{}, 1),
	}
	if opt.AckTimeout > 0 {
		p.ackTimeout = opt.AckTimeout
	}
	return p
}

// SMSSent devuelve cuántas veces salió el SMS de un mensaje.
func (p *Phone) SMSSent(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.smsSent[id]
}

// Pending cuenta los status e inbound sin confirmar.
func (p *Phone) Pending() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.queue)
}

// DropAcks omite los siguientes n acks de mensajes send, como si se perdieran.
func (p *Phone) DropAcks(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dropAcks = n
}

// Disconnect corta la conexión sin aviso.
func (p *Phone) Disconnect() {
	p.mu.Lock()
	c := p.conn
	p.mu.Unlock()
	if c != nil {
		_ = c.CloseNow()
	}
}

// InboundID calcula el id de un SMS recibido.
func InboundID(from string, at core.Time, sim int, content string) string {
	h := sha256.Sum256([]byte(strings.Join([]string{from, fmt.Sprint(int64(at)), fmt.Sprint(sim), content}, "\x1f")))
	return hex.EncodeToString(h[:])
}

// Receive simula que llega un SMS y devuelve su id.
func (p *Phone) Receive(from, content string) string {
	at := core.FromTime(time.Now().Truncate(time.Second)) // el SMSC solo da segundos
	sim := 1
	id := InboundID(from, at, sim, content)
	p.enqueue("inbound:"+id, func(seq int64) any {
		return proto.Inbound{Type: "inbound", Seq: seq, ID: id, From: from, Content: content, SIM: &sim, At: at}
	})
	return id
}

func (p *Phone) enqueue(key string, build func(int64) any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if slices.ContainsFunc(p.queue, func(i *pending) bool { return i.key == key }) {
		return
	}
	p.queue = append(p.queue, &pending{key: key, build: build})
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Run mantiene la conexión y reintenta hasta que termine ctx o se revoque el token.
func (p *Phone) Run(ctx context.Context) error {
	wait := 100 * time.Millisecond
	for {
		start := time.Now()
		err := p.connect(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrRevoked) {
			return err
		}
		p.opt.Log("desconectado: %v", err)
		if time.Since(start) > 10*time.Second {
			wait = 100 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = min(wait*2, 10*time.Second)
	}
}

// ErrRevoked indica que el servidor rechazó el token.
var ErrRevoked = errors.New("token inválido o revocado")

// link es el estado de una conexión: los seq y refs no sobreviven a ella.
type link struct {
	p    *Phone
	seq  int64
	refs map[int64]string
	beat time.Time
}

func (p *Phone) newLink() *link {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, i := range p.queue {
		i.last = time.Time{} // al reconectar se reenvía todo lo pendiente
	}
	return &link{p: p, refs: map[int64]string{}}
}

func (l *link) next() int64 { l.seq++; return l.seq }

// due arma lo que toca enviar: heartbeat y pendientes sin ack.
func (l *link) due() (out []any) {
	p := l.p
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(l.beat) >= p.heartbeat {
		l.beat = time.Now()
		battery, level := 87, 3
		out = append(out, proto.Heartbeat{
			Type: "heartbeat", Seq: l.next(), Battery: &battery, Charging: true, Signal: &level,
			Network: "wifi", SIMs: []proto.SIM{{ID: 1, Slot: 0, Carrier: "Simulada"}}, AppVersion: "fakephone",
		})
	}
	for _, i := range p.queue {
		if time.Since(i.last) < p.ackTimeout {
			continue
		}
		i.last = time.Now()
		seq := l.next()
		l.refs[seq] = i.key
		out = append(out, i.build(seq))
	}
	return out
}

// receive procesa un mensaje del servidor y devuelve la respuesta inmediata.
func (l *link) receive(raw []byte) (out []any) {
	p := l.p
	var env struct {
		Type string `json:"type"`
		Seq  int64  `json:"seq"`
		Ref  int64  `json:"ref"`
		Code string `json:"code"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return nil
	}
	switch env.Type {
	case "config":
		var c proto.Config
		if json.Unmarshal(raw, &c) == nil {
			p.mu.Lock()
			if c.HeartbeatSec > 0 {
				p.heartbeat = time.Duration(c.HeartbeatSec) * time.Second
			}
			if p.opt.AckTimeout == 0 && c.AckTimeoutSec > 0 {
				p.ackTimeout = time.Duration(c.AckTimeoutSec) * time.Second
			}
			p.mu.Unlock()
		}
	case "ack", "error":
		p.mu.Lock()
		if key, ok := l.refs[env.Ref]; ok {
			p.queue = slices.DeleteFunc(p.queue, func(i *pending) bool { return i.key == key })
		}
		p.mu.Unlock()
		if env.Type == "error" {
			p.opt.Log("rechazado por el servidor: %s", env.Code)
		}
	case "send":
		var m proto.Send
		if json.Unmarshal(raw, &m) != nil {
			return nil
		}
		p.accept(m)
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.dropAcks > 0 {
			p.dropAcks--
			return nil
		}
		out = append(out, proto.Ack{Type: "ack", Seq: l.next(), Ref: env.Seq})
	}
	return out
}

// accept guarda el mensaje y simula el envío, solo la primera vez que lo ve.
func (p *Phone) accept(m proto.Send) {
	p.mu.Lock()
	again, known := p.statuses[m.ID]
	p.mu.Unlock()
	if known {
		if len(again) > 0 {
			again[len(again)-1]()
		}
		return
	}
	parts := core.CountParts(m.Content)
	status := func(s core.Status, errText string) func() {
		at := core.FromTime(time.Now())
		return func() {
			p.enqueue("status:"+m.ID+":"+string(s), func(seq int64) any {
				return proto.Status{Type: "status", Seq: seq, ID: m.ID, Status: s, Error: errText, PartsSent: parts, PartsTotal: parts, At: at}
			})
		}
	}
	var list []func()
	switch {
	case time.Now().After(m.ExpiresAt.Std()):
		list = append(list, status(core.Failed, "expired"))
	case strings.Contains(m.Content, MarkFail):
		list = append(list, status(core.Failed, "sms_generic_failure"))
	default:
		list = append(list, status(core.Sent, ""))
		if !strings.Contains(m.Content, MarkNoReceipt) {
			list = append(list, status(core.Delivered, ""))
		}
	}
	if p.opt.Reorder {
		slices.Reverse(list)
	}
	p.mu.Lock()
	p.statuses[m.ID] = list
	if m.ExpiresAt.Std().After(time.Now()) {
		p.smsSent[m.ID]++
	}
	p.mu.Unlock()
	p.opt.Log("SMS a %s (%d partes): %s", m.To, parts, m.Content)
	for _, f := range list {
		f()
	}
}

func (p *Phone) connect(ctx context.Context) error {
	if p.opt.Polling {
		return p.poll(ctx)
	}
	c, res, err := websocket.Dial(ctx, p.opt.URL+"/v1/phone/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + p.opt.Token}}, Subprotocols: []string{proto.Subprotocol},
	})
	if err != nil {
		if res != nil && res.StatusCode == http.StatusUnauthorized {
			return ErrRevoked
		}
		return err
	}
	defer func() { _ = c.CloseNow() }()
	c.SetReadLimit(proto.MaxFrame)
	p.mu.Lock()
	p.conn = c
	p.mu.Unlock()
	p.opt.Log("conectado")

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	in, failed := make(chan []byte), make(chan error, 1)
	go func() {
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				failed <- err
				return
			}
			select {
			case in <- b:
			case <-ctx.Done():
				return
			}
		}
	}()
	l := p.newLink()
	out := l.due()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		for _, m := range out {
			b, err := json.Marshal(m)
			if err != nil {
				return err
			}
			if err := c.Write(ctx, websocket.MessageText, b); err != nil {
				break // el lector informará la causa del cierre
			}
		}
		out = nil
		select {
		case err := <-failed:
			if websocket.CloseStatus(err) == proto.CloseRevoked {
				return ErrRevoked
			}
			return err
		case b := <-in:
			out = l.receive(b)
		case <-p.wake:
			out = l.due()
		case <-tick.C:
			out = l.due()
		}
	}
}

func (p *Phone) poll(ctx context.Context) error {
	l := p.newLink()
	session := rand.Text()
	var replies []any
	for {
		msgs := append(replies, l.due()...)
		if msgs == nil {
			msgs = []any{}
		}
		body, err := json.Marshal(map[string]any{"session": session, "wait_sec": 1, "messages": msgs})
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.opt.URL+"/v1/phone/poll", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+p.opt.Token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		var got struct {
			Messages []json.RawMessage `json:"messages"`
		}
		err = json.NewDecoder(res.Body).Decode(&got)
		_ = res.Body.Close()
		switch {
		case res.StatusCode == http.StatusUnauthorized:
			return ErrRevoked
		case res.StatusCode != http.StatusOK:
			return fmt.Errorf("HTTP %d", res.StatusCode)
		case err != nil:
			return err
		}
		replies = nil
		for _, m := range got.Messages {
			replies = append(replies, l.receive(m)...)
		}
	}
}
