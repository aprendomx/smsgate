// Package e2e prueba el servidor completo contra un teléfono simulado.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aprendomx/smsgate/server/internal/api"
	"github.com/aprendomx/smsgate/server/internal/fakephone"
	"github.com/aprendomx/smsgate/server/internal/httpx"
	"github.com/aprendomx/smsgate/server/internal/phone"
	"github.com/aprendomx/smsgate/server/internal/proto"
	"github.com/aprendomx/smsgate/server/internal/store"
	"github.com/aprendomx/smsgate/server/internal/webhook"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type world struct {
	t       *testing.T
	st      *store.Store
	db      string
	srv     *httptest.Server
	key     string
	phoneID string
	token   string
	logs    *syncBuffer
	events  chan map[string]any
}

func start(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, db: filepath.Join(t.TempDir(), "t.db"), logs: &syncBuffer{}, events: make(chan map[string]any, 100)}
	ctx, cancel := context.WithCancel(context.Background())
	var err error
	w.st, err = store.Open(ctx, w.db, store.Options{OptOutKeywords: []string{"STOP"}})
	w.ok(err)
	log := slog.New(slog.NewTextHandler(w.logs, nil))
	auth := &httpx.Auth{Store: w.st, Log: log}
	hub := phone.NewHub(w.st, auth, log, phone.Options{RatePerMin: 100, AckTimeout: 300 * time.Millisecond})
	w.srv = httptest.NewServer(api.New(w.st, hub, auth, log, ""))
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var e map[string]any
		_ = json.NewDecoder(r.Body).Decode(&e)
		w.events <- e
	}))
	var wg sync.WaitGroup
	wg.Go(func() { hub.Run(ctx) })
	wg.Go(func() { webhook.NewSender(true).Run(ctx, w.st, log) })
	t.Cleanup(func() {
		cancel()
		wg.Wait()
		w.srv.Close()
		hook.Close()
		_ = w.st.Close()
	})
	_, err = w.st.AddWebhook(ctx, hook.URL, strings.Join(store.Events, ","), false)
	w.ok(err)
	w.phoneID, w.token, err = w.st.AddPhone(ctx, "sim", "")
	w.ok(err)
	_, w.key, err = w.st.AddAPIKey(ctx, "t", "send,read")
	w.ok(err)
	return w
}

func (w *world) ok(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// phone arranca un teléfono simulado y devuelve el canal donde termina Run.
func (w *world) phone(o fakephone.Options) (*fakephone.Phone, <-chan error) {
	o.URL, o.Token = w.srv.URL, w.token
	if o.AckTimeout == 0 {
		o.AckTimeout = 300 * time.Millisecond
	}
	p := fakephone.New(o)
	ctx, cancel := context.WithCancel(context.Background())
	end := make(chan error, 1)
	stopped := make(chan struct{})
	go func() { end <- p.Run(ctx); close(stopped) }()
	w.t.Cleanup(func() { cancel(); <-stopped })
	return p, end
}

func (w *world) call(method, path, body string, want int) map[string]any {
	w.t.Helper()
	req, err := http.NewRequest(method, w.srv.URL+path, strings.NewReader(body))
	w.ok(err)
	req.Header.Set("Authorization", "Bearer "+w.key)
	res, err := http.DefaultClient.Do(req)
	w.ok(err)
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	w.ok(err)
	if res.StatusCode != want {
		w.t.Fatalf("%s %s = %d %s; quería %d", method, path, res.StatusCode, b, want)
	}
	var v map[string]any
	w.ok(json.Unmarshal(b, &v))
	return v
}

func (w *world) send(content string) string {
	w.t.Helper()
	b, _ := json.Marshal(map[string]any{"to": "5512345678", "content": content})
	v := w.call("POST", "/v1/messages", string(b), 202)
	return v["messages"].([]any)[0].(map[string]any)["id"].(string)
}

func (w *world) eventually(what string, f func() bool) {
	w.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if f() {
			return
		}
	}
	w.t.Fatalf("no ocurrió: %s\n%s", what, w.logs)
}

func (w *world) reaches(id, status string) {
	w.t.Helper()
	w.eventually(id+" → "+status, func() bool { return w.call("GET", "/v1/messages/"+id, "", 200)["status"] == status })
}

func testTransport(t *testing.T, polling bool) {
	w := start(t)
	early := w.send("antes de conectar")
	p, _ := w.phone(fakephone.Options{Polling: polling, Reorder: true})
	w.reaches(early, "delivered")
	w.reaches(w.send("hola #fail"), "failed")
	w.reaches(w.send("hola #nodlr"), "sent")
	last := w.send("último")
	w.reaches(last, "delivered")

	in := p.Receive("5512345678", "OK")
	w.eventually("inbound", func() bool { return len(w.call("GET", "/v1/inbound?from=5512345678", "", 200)["inbound"].([]any)) == 1 })
	if m := w.call("GET", "/v1/inbound/"+in, "", 200); m["in_reply_to"] != last || m["from"] != "+525512345678" {
		t.Fatalf("%v", m)
	}
	if n := w.call("GET", "/health", "", 200)["phones_online"]; n != 1.0 {
		t.Fatalf("en línea: %v", n)
	}
	w.eventually("la cola del teléfono se vacía", func() bool { return p.Pending() == 0 })

	want := map[string]bool{"phone.online": true, "message.delivered": true, "message.failed": true, "message.received": true, "message.sent": true}
	for len(want) > 0 {
		select {
		case e := <-w.events:
			delete(want, e["type"].(string))
		case <-time.After(5 * time.Second):
			t.Fatalf("faltan webhooks: %v", want)
		}
	}
	if l := w.logs.String(); strings.Contains(l, "5512345678") || strings.Contains(l, "hola") || strings.Contains(l, "OK") || strings.Contains(l, w.token) {
		t.Fatalf("los logs filtran datos:\n%s", l)
	}
}

func TestWebSocket(t *testing.T)   { testTransport(t, false) }
func TestLongPolling(t *testing.T) { testTransport(t, true) }

func TestLostAckDoesNotDuplicateSMS(t *testing.T) {
	w := start(t)
	p, _ := w.phone(fakephone.Options{})
	p.DropAcks(1000)
	id := w.send("una vez")
	w.reaches(id, "delivered")
	if n := p.SMSSent(id); n != 1 {
		t.Fatalf("salieron %d SMS", n)
	}
}

func TestReconnectMidDelivery(t *testing.T) {
	w := start(t)
	p, _ := w.phone(fakephone.Options{})
	var ids []string
	for range 15 {
		ids = append(ids, w.send("m"))
		p.DropAcks(1)
		p.Disconnect()
		p.Receive("5587654321", ids[len(ids)-1]) // contenido distinto en cada uno
	}
	for _, id := range ids {
		w.reaches(id, "delivered")
		if n := p.SMSSent(id); n != 1 {
			t.Errorf("%s salió %d veces", id, n)
		}
	}
	w.eventually("llegan los 15 recibidos", func() bool {
		return len(w.call("GET", "/v1/inbound?from=5587654321", "", 200)["inbound"].([]any)) == 15
	})
}

// raw es un teléfono manual que no responde nada por su cuenta.
func (w *world) raw() *websocket.Conn {
	w.t.Helper()
	c, _, err := websocket.Dial(w.t.Context(), w.srv.URL+"/v1/phone/ws",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + w.token}}})
	w.ok(err)
	w.t.Cleanup(func() { _ = c.CloseNow() })
	return c
}

func (w *world) read(c *websocket.Conn, typ string) map[string]any {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(w.t.Context(), 5*time.Second)
	defer cancel()
	for {
		_, b, err := c.Read(ctx)
		w.ok(err)
		var m map[string]any
		w.ok(json.Unmarshal(b, &m))
		if m["type"] == typ {
			return m
		}
	}
}

func TestServerResendsWithoutAck(t *testing.T) {
	w := start(t)
	c := w.raw()
	id := w.send("x")
	a, b := w.read(c, "send"), w.read(c, "send")
	if a["id"] != id || b["id"] != id || a["seq"] == b["seq"] {
		t.Fatalf("%v %v", a, b)
	}
	c2 := w.raw() // y también al reconectar
	if m := w.read(c2, "send"); m["id"] != id {
		t.Fatalf("%v", m)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := c.Read(ctx); err != nil {
			if websocket.CloseStatus(err) != proto.CloseReplaced {
				t.Fatalf("la conexión anterior cerró con %v", err)
			}
			break
		}
	}
}

func TestInvalidMessagesAreRejected(t *testing.T) {
	w := start(t)
	c := w.raw()
	for i, m := range []string{
		`{"type":"futuro","seq":1}`, `no es json`,
		`{"type":"status","seq":3,"id":"nada","status":"sent","at":"2026-12-10T18:00:00Z"}`,
		`{"type":"inbound","seq":4,"id":"x","from":"1","content":"x","at":null}`,
	} {
		w.ok(c.Write(t.Context(), websocket.MessageText, []byte(m)))
		if i < 2 {
			continue
		}
		if e := w.read(c, "error"); e["ref"] != float64(i+1) {
			t.Fatalf("%v", e)
		}
	}
}

func TestRevocationFromAnotherProcess(t *testing.T) {
	w := start(t)
	_, end := w.phone(fakephone.Options{})
	w.eventually("en línea", func() bool { n, _ := w.st.PhonesOnline(t.Context()); return n == 1 })
	cli, err := store.Open(t.Context(), w.db, store.Options{}) // como lo hace el CLI
	w.ok(err)
	began := time.Now()
	w.ok(cli.RevokePhone(t.Context(), w.phoneID))
	w.ok(cli.Close())
	select {
	case err := <-end:
		if !errors.Is(err, fakephone.ErrRevoked) {
			t.Fatal(err)
		}
		if d := time.Since(began); d > 1500*time.Millisecond {
			t.Errorf("tardó %v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("la conexión sigue abierta")
	}
}

func TestAPIErrors(t *testing.T) {
	w := start(t)
	code := func(v map[string]any) any { return v["error"].(map[string]any)["code"] }
	for _, c := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{"POST", "/v1/messages", `{`, 400, "invalid_request"},
		{"POST", "/v1/messages", `{"to":"5512345678"}`, 400, "invalid_request"},
		{"POST", "/v1/messages", `{"to":5,"content":"x"}`, 400, "invalid_request"},
		{"POST", "/v1/messages", `{"to":"1","content":"x"}`, 422, "invalid_number"},
		{"POST", "/v1/messages", `{"content":"` + strings.Repeat("a", 70<<10) + `"}`, 413, "body_too_large"},
		{"GET", "/v1/messages?limit=0", "", 400, "invalid_request"},
		{"GET", "/v1/messages?cursor=x", "", 400, "invalid_request"},
		{"GET", "/v1/messages?status=x", "", 400, "invalid_request"},
		{"GET", "/v1/messages/x", "", 404, "not_found"},
		{"GET", "/nada", "", 404, "not_found"},
	} {
		if got := code(w.call(c.method, c.path, c.body, c.status)); got != c.code {
			t.Errorf("%s %.40s: %v; quería %s", c.method, c.path, got, c.code)
		}
	}
}

func TestOptOutAndConversation(t *testing.T) {
	w := start(t)
	p, _ := w.phone(fakephone.Options{})
	w.reaches(w.send("aviso"), "delivered")
	p.Receive("+5215512345678", "stop")
	w.eventually("baja", func() bool { return w.call("GET", "/v1/conversations/5512345678", "", 200)["opted_out"] == true })
	v := w.call("POST", "/v1/messages", `{"to":["5512345678"],"content":"x"}`, 422)
	if v["error"].(map[string]any)["code"] != "opted_out" {
		t.Fatalf("%v", v)
	}
	items := w.call("GET", "/v1/conversations/%2B525512345678", "", 200)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("%v", items)
	}
	var got []string
	cursor := ""
	for {
		v := w.call("GET", "/v1/conversations/5512345678?limit=1"+cursor, "", 200)
		got = append(got, v["items"].([]any)[0].(map[string]any)["id"].(string))
		if v["next_cursor"] == nil {
			break
		}
		cursor = "&cursor=" + v["next_cursor"].(string)
	}
	if len(got) != 2 || got[0] == got[1] {
		t.Fatalf("%v", got)
	}
}

func TestLegacyAPI(t *testing.T) {
	w := start(t)
	v := w.call("POST", "/send", `{"to":["5512345678","tel: +52 55 8765/4321","5512345678"],"message":"  hola  "}`, 202)
	jobs := v["jobs"].([]any)
	id := func(i int) string { return jobs[i].(map[string]any)["id"].(string) }
	if len(jobs) != 3 || id(0) != id(2) || id(0) == id(1) || jobs[1].(map[string]any)["to"] != "+525587654321" || v["rejected"] != nil {
		t.Fatalf("%v", v)
	}
	if j := w.call("GET", "/jobs/"+id(0), "", 200); j["status"] != "queued" || j["message"] != "hola" || j["sent"] != nil || j["error"] != nil {
		t.Fatalf("%v", j)
	}
	c := w.raw()
	w.read(c, "send")
	if j := w.call("GET", "/jobs/"+id(0), "", 200); j["status"] != "submitted" || len(j["submitted"].(string)) != len("2006-01-02T15:04:05") {
		t.Fatalf("%v", j)
	}
	p, _ := w.phone(fakephone.Options{})
	w.reaches(id(0), "delivered")
	if j := w.call("GET", "/jobs/"+id(0), "", 200); j["status"] != "delivered" || j["sent"] == nil || j["delivered"] == nil {
		t.Fatalf("%v", j)
	}

	p.Receive("5512345678", "STOP")
	w.eventually("baja", func() bool { out, _ := w.st.IsOptedOut(t.Context(), "+525512345678"); return out })
	v = w.call("POST", "/send", `{"to":["5512345678","5587654321"],"message":"x"}`, 202)
	if len(v["jobs"].([]any)) != 1 || len(v["rejected"].([]any)) != 1 {
		t.Fatalf("%v", v)
	}
	before := len(w.call("GET", "/v1/messages", "", 200)["messages"].([]any))
	for _, body := range []string{
		`{"to":["5587654321","12"],"message":"x"}`, // uno inválido detiene a todos
		`{"to":"5512345678","message":"x"}`, `{"to":"5587654321","message":" "}`, `{"to":[],"message":"x"}`, `{"to":"","message":"x"}`, `{`,
	} {
		if _, ok := w.call("POST", "/send", body, 400)["error"].(string); !ok {
			t.Errorf("%s: error debe ser un string", body)
		}
	}
	if n := len(w.call("GET", "/v1/messages", "", 200)["messages"].([]any)); n != before {
		t.Errorf("se encolaron %d mensajes de más", n-before)
	}
	if e := w.call("GET", "/jobs/abc", "", 404)["error"]; e != "no existe" {
		t.Errorf("%v", e)
	}
	w.key = "mala"
	if _, ok := w.call("GET", "/jobs/"+id(0), "", 401)["error"].(string); !ok {
		t.Error("error debe ser un string")
	}
}
