package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/proto"
)

type env struct {
	*Store
	t     *testing.T
	ctx   context.Context
	clock time.Time
	phone string
	key   string
}

const num = "+525512345678"

func setup(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, ctx: context.Background(), clock: time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)}
	s, err := Open(e.ctx, filepath.Join(t.TempDir(), "a b?.db"), Options{
		OptOutKeywords: []string{"STOP", "BAJA"}, Now: func() time.Time { return e.clock }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	e.Store = s
	e.phone, _, err = s.AddPhone(e.ctx, "uno", "")
	e.ok(err)
	e.key, _, err = s.AddAPIKey(e.ctx, "prueba", "send")
	e.ok(err)
	_, err = s.AddWebhook(e.ctx, "https://example.com", strings.Join(Events, ","), false)
	e.ok(err)
	return e
}

func (e *env) ok(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) code(err error, code string) {
	e.t.Helper()
	var ce *core.Error
	if !errors.As(err, &ce) || ce.Code != code {
		e.t.Fatalf("error = %v; quería %s", err, code)
	}
}

func (e *env) create(content string, to ...string) string {
	e.t.Helper()
	a, _, err := e.CreateMessages(e.ctx, NewMessages{To: to, Content: content})
	e.ok(err)
	return a[0].ID
}

func (e *env) claim(rate int) *Message {
	e.t.Helper()
	m, err := e.ClaimNext(e.ctx, e.phone, rate)
	e.ok(err)
	return m
}

func (e *env) status(id string, s core.Status, errText string) {
	e.t.Helper()
	e.ok(e.ApplyStatus(e.ctx, e.phone, proto.Status{ID: id, Status: s, Error: errText, At: e.now()}))
}

func (e *env) want(id string, s core.Status, errText string) Message {
	e.t.Helper()
	m, err := e.Message(e.ctx, id)
	e.ok(err)
	got := ""
	if m.Error != nil {
		got = *m.Error
	}
	if m.Status != s || got != errText {
		e.t.Fatalf("estado = %s/%q; quería %s/%q", m.Status, got, s, errText)
	}
	return m
}

func (e *env) events() []string {
	e.t.Helper()
	ds, err := e.DueDeliveries(e.ctx, 100)
	e.ok(err)
	out := []string{}
	for _, d := range ds {
		out = append(out, d.Event)
	}
	return out
}

func (e *env) wantEvents(want ...string) {
	e.t.Helper()
	if got := strings.Join(e.events(), " "); got != strings.Join(want, " ") {
		e.t.Fatalf("eventos = %s; quería %v", got, want)
	}
}

func TestFilePermissionsAndReopen(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.db")
	for range 2 {
		s, err := Open(context.Background(), p, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if v, _ := s.SchemaVersion(context.Background()); v != 2 {
			t.Fatalf("versión %d", v)
		}
		_ = s.Close()
	}
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("permisos %v, %v", fi.Mode(), err)
	}
}

func TestTokensAndRevocation(t *testing.T) {
	e := setup(t)
	id, tok, err := e.AddAPIKey(e.ctx, "k", "send,read")
	e.ok(err)
	k, err := e.APIKeyByToken(e.ctx, tok)
	e.ok(err)
	if !k.Can(PermRead) || !k.Can(PermSend) || k.Can(PermAdmin) {
		t.Fatal("permisos")
	}
	e.ok(e.RevokeAPIKey(e.ctx, id))
	_, err = e.APIKeyByToken(e.ctx, tok)
	e.code(err, "not_found")
	e.code(e.RevokeAPIKey(e.ctx, id), "not_found")
	_, _, err = e.AddAPIKey(e.ctx, "k", "root")
	e.code(err, "invalid_request")
}

func TestIdempotency(t *testing.T) {
	e := setup(t)
	r := NewMessages{APIKeyID: e.key, RequestID: "r1", To: []string{"5512345678"}, Content: "hola"}
	a, _, err := e.CreateMessages(e.ctx, r)
	e.ok(err)
	if a[0].Duplicate {
		t.Fatal("no es duplicado")
	}
	e.claim(10)

	r.To = []string{num, "(55) 1234 5678", "5587654321"} // mismo número dos veces y uno nuevo
	b, _, err := e.CreateMessages(e.ctx, r)
	e.ok(err)
	if len(b) != 2 || b[0].ID != a[0].ID || !b[0].Duplicate || b[0].Status != core.Dispatched || b[1].Duplicate {
		t.Fatalf("%+v", b)
	}

	r.Content = "otro"
	_, _, err = e.CreateMessages(e.ctx, r)
	e.code(err, "request_id_conflict")

	other, _, err := e.AddAPIKey(e.ctx, "otra", "send")
	e.ok(err)
	r.APIKeyID = other
	c, _, err := e.CreateMessages(e.ctx, r)
	e.ok(err)
	if c[0].Duplicate {
		t.Fatal("request_id es por api key")
	}
}

func TestCreateRejections(t *testing.T) {
	e := setup(t)
	a, r, err := e.CreateMessages(e.ctx, NewMessages{To: []string{"123", num}, Content: "x"})
	e.ok(err)
	if len(a) != 1 || len(r) != 1 || r[0] != (Rejected{"123", "invalid_number"}) {
		t.Fatalf("%+v %+v", a, r)
	}
	_, _, err = e.CreateMessages(e.ctx, NewMessages{To: []string{num}, Content: strings.Repeat("a", 1531)})
	e.code(err, "invalid_request")
	_, _, err = e.CreateMessages(e.ctx, NewMessages{To: []string{num}, Content: "x", PhoneID: "nada"})
	e.code(err, "invalid_request")
	_, _, err = e.AddPhone(e.ctx, "dos", "")
	e.ok(err)
	_, _, err = e.CreateMessages(e.ctx, NewMessages{To: []string{num}, Content: "x"})
	e.code(err, "invalid_request")
}

func TestStatusOrder(t *testing.T) {
	e := setup(t)
	id := e.create("a", num)
	e.claim(10)
	e.status(id, core.Delivered, "") // llega antes que sent
	e.status(id, core.Sent, "")
	e.status(id, core.Failed, "x")
	e.status(id, core.Delivered, "") // duplicado
	if m := e.want(id, core.Delivered, ""); m.SentAt == nil || m.DeliveredAt == nil || m.FailedAt != nil {
		t.Fatalf("%+v", m)
	}
	e.wantEvents(EventDelivered)

	id = e.create("b", num)
	e.claim(10)
	e.status(id, core.Sent, "")
	e.status(id, core.Sent, "")
	e.status(id, core.Failed, "delivery_failed")
	e.status(id, core.Delivered, "")
	e.want(id, core.Failed, "delivery_failed")
	e.wantEvents(EventDelivered, EventSent, EventFailed)

	id = e.create("c", num)
	e.claim(10)
	e.status(id, core.Failed, "expired")
	e.want(id, core.Expired, "")
}

func TestStatusRejected(t *testing.T) {
	e := setup(t)
	id := e.create("a", num)
	other, _, err := e.AddPhone(e.ctx, "dos", "")
	e.ok(err)
	e.code(e.ApplyStatus(e.ctx, other, proto.Status{ID: id, Status: core.Sent, At: 1}), "unknown_message")
	e.code(e.ApplyStatus(e.ctx, e.phone, proto.Status{ID: id, Status: core.Queued, At: 1}), "invalid_message")
	e.code(e.ApplyStatus(e.ctx, e.phone, proto.Status{ID: id, Status: core.Sent}), "invalid_message")
}

func TestRateLimitCountsParts(t *testing.T) {
	e := setup(t)
	e.create(strings.Repeat("a", 400), num) // 3 partes
	e.create("b", num)
	e.create("c", num)
	if m := e.claim(4); m == nil || m.Parts != 3 {
		t.Fatalf("%+v", m)
	}
	if e.claim(4) == nil {
		t.Fatal("cabía una parte más")
	}
	if e.claim(4) != nil {
		t.Fatal("excedió el límite")
	}
	e.clock = e.clock.Add(61 * time.Second)
	if e.claim(4) == nil {
		t.Fatal("la ventana ya pasó")
	}
	e.clock = e.clock.Add(61 * time.Second)
	e.create(strings.Repeat("a", 400), num)
	if e.claim(2) == nil {
		t.Fatal("con la ventana vacía debe salir aunque exceda el límite")
	}
}

func TestExpiry(t *testing.T) {
	e := setup(t)
	a := e.create("a", num)
	e.claim(10)
	b := e.create("b", num)
	e.clock = e.clock.Add(24 * time.Hour)
	if e.claim(10) != nil {
		t.Fatal("no se despacha un mensaje vencido")
	}
	e.ok(e.Sweep(e.ctx, false))
	e.want(a, core.Dispatched, "")
	e.want(b, core.Expired, "")
	e.clock = e.clock.Add(48 * time.Hour)
	e.ok(e.Sweep(e.ctx, false))
	e.want(a, core.Failed, "outcome_unknown")
	e.wantEvents(EventExpired, EventFailed)
}

func TestUnackedAndAck(t *testing.T) {
	e := setup(t)
	id := e.create("a", num)
	e.claim(10)
	u, err := e.Unacked(e.ctx, e.phone)
	e.ok(err)
	if len(u) != 1 {
		t.Fatal("falta el mensaje sin ack")
	}
	e.ok(e.AckMessage(e.ctx, e.phone, id))
	if u, _ = e.Unacked(e.ctx, e.phone); len(u) != 0 {
		t.Fatal("ya tenía ack")
	}
}

func (e *env) inbound(id, from, content string) Inbound {
	e.t.Helper()
	e.ok(e.AddInbound(e.ctx, e.phone, proto.Inbound{ID: id, From: from, Content: content, At: e.now()}))
	m, err := e.InboundByID(e.ctx, id)
	e.ok(err)
	return m
}

func TestInboundDedupAndReply(t *testing.T) {
	e := setup(t)
	if m := e.inbound("i0", "5512345678", "hola"); m.InReplyTo != nil || m.From != num {
		t.Fatalf("%+v", m)
	}
	first := e.create("1", num)
	e.claim(10)
	e.clock = e.clock.Add(time.Hour)
	second := e.create("2", num)
	e.claim(10)
	e.status(second, core.Failed, "x")
	e.create("3, sin despachar", num)
	e.clock = e.clock.Add(time.Hour)
	if m := e.inbound("i1", num, "OK"); m.InReplyTo == nil || *m.InReplyTo != first {
		t.Fatalf("in_reply_to = %v", m.InReplyTo)
	}
	e.inbound("i1", num, "OK")
	list, err := e.InboundList(e.ctx, num, nil, Page{Limit: 10})
	e.ok(err)
	if len(list) != 2 || list[0].ID != "i1" {
		t.Fatalf("%+v", list)
	}
	e.wantEvents(EventReceived, EventFailed, EventReceived)
	e.clock = e.clock.Add(72 * time.Hour)
	if m := e.inbound("i2", num, "tarde"); m.InReplyTo != nil {
		t.Fatal("fuera de las 72 h")
	}
	if m := e.inbound("i3", "TELCEL", "STOP"); m.From != "TELCEL" || m.OptOut {
		t.Fatalf("%+v", m)
	}
}

func TestOptOut(t *testing.T) {
	e := setup(t)
	queued := e.create("a", num)
	if !e.inbound("i1", num, " baja. ").OptOut {
		t.Fatal("debía ser baja")
	}
	e.want(queued, core.Failed, "opted_out")
	_, r, err := e.CreateMessages(e.ctx, NewMessages{To: []string{num}, Content: "x"})
	e.ok(err)
	if len(r) != 1 || r[0].Code != "opted_out" {
		t.Fatalf("%+v", r)
	}
	e.ok(e.RemoveOptOut(e.ctx, "5512345678"))
	e.inbound("i1", num, " baja. ") // un reenvío no repite la baja
	e.create("b", num)

	e.inbound("i2", num, "STOP")
	e.opt.OptOutKeywords = nil
	e.create("desactivado", num)
}

func TestRevokePhone(t *testing.T) {
	e := setup(t)
	a := e.create("a", num)
	e.claim(10)
	b := e.create("b", num)
	e.ok(e.RevokePhone(e.ctx, e.phone))
	e.want(a, core.Failed, "outcome_unknown")
	e.want(b, core.Failed, "phone_revoked")
	if ok, _ := e.PhoneActive(e.ctx, e.phone); ok {
		t.Fatal("sigue activo")
	}
	e.code(e.Heartbeat(e.ctx, e.phone, proto.Heartbeat{}), "not_found")
	_, _, err := e.CreateMessages(e.ctx, NewMessages{To: []string{num}, Content: "x"})
	e.code(err, "no_phone")
}

func TestOnlineOffline(t *testing.T) {
	e := setup(t)
	e.ok(e.Heartbeat(e.ctx, e.phone, proto.Heartbeat{SIMs: []proto.SIM{{ID: 1, Carrier: "Telcel"}}}))
	e.ok(e.Heartbeat(e.ctx, e.phone, proto.Heartbeat{}))
	e.clock = e.clock.Add(OfflineAfter + time.Second)
	e.ok(e.Sweep(e.ctx, false))
	e.wantEvents(EventPhoneOnline)
	e.ok(e.Sweep(e.ctx, true))
	e.ok(e.Sweep(e.ctx, true))
	e.wantEvents(EventPhoneOnline, EventPhoneOffline)
	if n, _ := e.PhonesOnline(e.ctx); n != 0 {
		t.Fatal("sigue en línea")
	}
}

func TestPagination(t *testing.T) {
	e := setup(t)
	want := []string{}
	for i := range 5 { // varios en el mismo milisegundo
		want = append([]string{e.create("m", num)}, want...)
		if i%2 == 1 {
			e.clock = e.clock.Add(time.Millisecond)
		}
	}
	var got []string
	p := Page{Limit: 2}
	for {
		l, err := e.Messages(e.ctx, MessageFilter{To: num, Page: p})
		e.ok(err)
		if len(l) == 0 {
			break
		}
		for _, m := range l {
			got = append(got, m.ID)
			p.Before = &Cursor{m.CreatedAt, m.ID}
		}
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("%v\n%v", got, want)
	}
	e.inbound("i1", num, "OK")
	c, err := e.Conversation(e.ctx, num, nil, Page{Limit: 2})
	e.ok(err)
	if len(c) != 2 || c[0].Direction != "inbound" || c[0].Status != nil || c[1].Status == nil {
		t.Fatalf("%+v", c)
	}
}

func TestWebhookContent(t *testing.T) {
	e := setup(t)
	h, err := e.AddWebhook(e.ctx, "https://example.org", EventReceived, true)
	e.ok(err)
	id := e.create("texto secreto", num)
	e.claim(10)
	e.status(id, core.Sent, "")
	e.inbound("i1", num, "respuesta")
	ds, err := e.DueDeliveries(e.ctx, 10)
	e.ok(err)
	if len(ds) != 3 {
		t.Fatalf("%d entregas", len(ds))
	}
	for _, d := range ds {
		has := strings.Contains(string(d.Body), `"content":"respuesta"`)
		if want := d.Event == EventReceived && d.WebhookID != h.ID; has != want || strings.Contains(string(d.Body), "secreto") {
			t.Errorf("%s: %s", d.Event, d.Body)
		}
	}
	e.ok(e.FinishAttempt(e.ctx, ds[0].ID, Attempt{OK: true, Code: 200}))
	e.ok(e.FinishAttempt(e.ctx, ds[1].ID, Attempt{Code: 500, Err: "HTTP 500", Retry: time.Minute}))
	if len(e.events()) != 1 {
		t.Fatal("solo queda una entrega para ahora")
	}
	e.clock = e.clock.Add(time.Minute)
	if len(e.events()) != 2 {
		t.Fatal("tocaba el reintento")
	}
	e.ok(e.RemoveWebhook(e.ctx, h.ID))
	e.ok(e.PurgeDeliveries(e.ctx, 0))
}

func TestResend(t *testing.T) {
	e := setup(t)
	keyID, _, err := e.AddAPIKey(e.ctx, "admin", PermAdmin)
	e.ok(err)
	id := e.create("hola", "5512345678")
	_, err = e.Resend(e.ctx, keyID, id)
	e.code(err, "invalid_request") // sigue en cola

	e.claim(10)
	e.status(id, core.Failed, "sms_no_service")
	first, err := e.Resend(e.ctx, keyID, id)
	e.ok(err)
	if first.ID == id || first.Content != "hola" || first.Status != core.Queued {
		t.Fatalf("%+v", first)
	}
	other, _, err := e.AddAPIKey(e.ctx, "otra", PermAdmin)
	e.ok(err)
	again, err := e.Resend(e.ctx, other, id)
	e.ok(err)
	if again.ID != first.ID {
		t.Fatal("un segundo reenvío creó otro mensaje")
	}
	e.want(id, core.Failed, "sms_no_service")
	if _, err := e.Resend(e.ctx, keyID, "nada"); err != ErrNotFound {
		t.Fatal(err)
	}
}

func TestThreads(t *testing.T) {
	e := setup(t)
	e.create("uno", "5511111111")
	e.create("dos", "5522222222")
	e.inbound("a", "TELCEL", "saldo")
	e.inbound("b", "5511111111", "respuesta")
	seen := map[string]Thread{}
	var p = Page{Limit: 2}
	for range 5 {
		list, err := e.Threads(e.ctx, p)
		e.ok(err)
		list, next := Cut(list, 2, func(t Thread) Cursor { return Cursor{t.Last.At, t.Number} })
		for _, th := range list {
			if _, dup := seen[th.Number]; dup {
				t.Fatalf("%s repetido", th.Number)
			}
			seen[th.Number] = th
		}
		if next == nil {
			break
		}
		p.Before, err = ParseCursor(*next)
		e.ok(err)
	}
	if len(seen) != 3 || seen["+525511111111"].Count != 2 || seen["TELCEL"].Last.Content != "saldo" {
		t.Fatalf("%+v", seen)
	}
}

func TestKeyScope(t *testing.T) {
	e := setup(t)
	two, _, err := e.AddPhone(e.ctx, "dos", "")
	e.ok(err)
	_, _, err = e.AddAPIKey(e.ctx, "x", "admin", two)
	e.code(err, "invalid_request") // admin siempre ve todo
	_, _, err = e.AddAPIKey(e.ctx, "x", "send", "nada")
	e.code(err, "invalid_request")
	id, tok, err := e.AddAPIKey(e.ctx, "solo dos", "send,read", two, two, "")
	e.ok(err)
	k, err := e.APIKeyByToken(e.ctx, tok)
	e.ok(err)
	if !slices.Equal(k.Phones, []string{two}) || k.Sees(e.phone) || !k.Sees(two) {
		t.Fatalf("%+v", k)
	}

	// Con dos teléfonos activos, la llave limitada no necesita phone_id.
	send := func(phone string) ([]Accepted, error) {
		a, _, err := e.CreateMessages(e.ctx, NewMessages{APIKeyID: id, To: []string{num}, Content: "x", PhoneID: phone, Phones: k.Phones})
		return a, err
	}
	a, err := send("")
	e.ok(err)
	if a[0].PhoneID != two {
		t.Fatal(a[0].PhoneID)
	}
	_, err = send(e.phone)
	e.code(err, "forbidden")
	_, _, err = e.CreateMessages(e.ctx, NewMessages{To: []string{num}, Content: "x"})
	e.code(err, "invalid_request") // sin límite y con dos teléfonos falta phone_id

	_, _, err = e.CreateMessages(e.ctx, NewMessages{To: []string{num}, Content: "de uno", PhoneID: e.phone})
	e.ok(err)
	list, err := e.Messages(e.ctx, MessageFilter{Phones: k.Phones, Page: Page{Limit: 10}})
	e.ok(err)
	if len(list) != 1 || list[0].PhoneID != two {
		t.Fatalf("%+v", list)
	}
	e.inbound("i1", num, "para uno")
	conv, err := e.Conversation(e.ctx, num, k.Phones, Page{Limit: 10})
	e.ok(err)
	if len(conv) != 1 || conv[0].PhoneID != two {
		t.Fatalf("%+v", conv)
	}
	in, err := e.InboundList(e.ctx, "", k.Phones, Page{Limit: 10})
	e.ok(err)
	if len(in) != 0 {
		t.Fatalf("%+v", in)
	}

	e.ok(e.UpdateAPIKey(e.ctx, id, "read", nil))
	k, err = e.APIKey(e.ctx, id)
	e.ok(err)
	if len(k.Phones) != 0 || !slices.Equal(k.Perms, []string{"read"}) {
		t.Fatalf("%+v", k)
	}
	e.ok(e.RevokePhone(e.ctx, two))
	e.code(e.UpdateAPIKey(e.ctx, id, "send", []string{two}), "invalid_request")
	e.ok(e.RevokeAPIKey(e.ctx, id))
	if err := e.UpdateAPIKey(e.ctx, id, "send", nil); err != ErrNotFound {
		t.Fatal(err)
	}
	if ok, err := e.APIKeyIsAdmin(e.ctx, id); ok || err != nil {
		t.Fatal(ok, err)
	}
}
