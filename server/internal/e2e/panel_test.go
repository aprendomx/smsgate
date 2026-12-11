package e2e

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/proto"
	"github.com/aprendomx/smsgate/server/internal/store"
)

type browser struct {
	*world
	c *http.Client
}

func (w *world) browser() *browser {
	jar, err := cookiejar.New(nil)
	w.ok(err)
	return &browser{w, &http.Client{Jar: jar}}
}

// do pide una página siguiendo redirecciones y devuelve la ruta final y el cuerpo.
func (b *browser) do(method, path string, form url.Values, want int, header ...string) (string, string) {
	b.t.Helper()
	req, err := http.NewRequest(method, b.srv.URL+path, strings.NewReader(form.Encode()))
	b.ok(err)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := b.c.Do(req)
	b.ok(err)
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	b.ok(err)
	if res.StatusCode != want {
		b.t.Fatalf("%s %s = %d; quería %d\n%s", method, path, res.StatusCode, want, body)
	}
	if !strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'none'") {
		b.t.Fatalf("%s %s sin CSP", method, path)
	}
	return res.Request.URL.Path, string(body)
}

func (b *browser) contains(body string, want ...string) {
	b.t.Helper()
	for _, s := range want {
		if !strings.Contains(body, s) {
			b.t.Fatalf("falta %q en:\n%s", s, body)
		}
	}
}

func (b *browser) login() (keyID string) {
	b.t.Helper()
	id, key, err := b.st.AddAPIKey(b.t.Context(), "panel", store.PermAdmin)
	b.ok(err)
	if path, _ := b.do("POST", "/panel/login", url.Values{"key": {key}}, 200); path != "/panel/" {
		b.t.Fatal(path)
	}
	return id
}

func (w *world) failed(content string) string {
	w.t.Helper()
	ctx := w.t.Context()
	acc, _, err := w.st.CreateMessages(ctx, store.NewMessages{To: []string{"5512345678"}, Content: content})
	w.ok(err)
	_, err = w.st.ClaimNext(ctx, w.phoneID, 1000)
	w.ok(err)
	w.ok(w.st.ApplyStatus(ctx, w.phoneID, proto.Status{
		ID: acc[0].ID, Status: core.Failed, Error: "sms_no_service", At: core.FromTime(time.Now()),
	}))
	return acc[0].ID
}

func TestPanelAccess(t *testing.T) {
	w := start(t)
	b := w.browser()
	id := w.failed("secreto")
	for _, p := range []string{"/panel/", "/panel/messages", "/panel/messages/" + id, "/panel/phones", "/panel/conversations/+525512345678", "/panel/x"} {
		if path, body := b.do("GET", p, nil, 200); path != "/panel/login" || strings.Contains(body, "secreto") {
			t.Fatalf("%s sin sesión lleva a %s", p, path)
		}
	}
	b.do("POST", "/panel/messages/"+id+"/resend", url.Values{}, 200) // termina en el login
	b.do("GET", "/panel/", nil, 401, "HX-Request", "true")
	b.do("POST", "/panel/login", url.Values{"key": {"sgk_mala"}}, 401)
	b.do("POST", "/panel/login", url.Values{"key": {w.key}}, 403) // send,read no basta

	keyID := b.login()
	u, _ := url.Parse(w.srv.URL + "/panel/")
	if c := b.c.Jar.Cookies(u); len(c) != 1 {
		t.Fatal(c)
	}
	if path, _ := b.do("GET", "/panel/phones", nil, 200); path != "/panel/phones" {
		t.Fatal(path)
	}
	// Otro sitio no puede usar la sesión.
	b.do("POST", "/panel/messages/"+id+"/resend", url.Values{}, 403, "Sec-Fetch-Site", "cross-site")
	m, err := w.st.Message(t.Context(), id)
	w.ok(err)
	if again, err := w.st.ResentAs(t.Context(), m); err != nil || again != "" {
		t.Fatal(again, err)
	}
	w.ok(w.st.RevokeAPIKey(t.Context(), keyID))
	if path, _ := b.do("GET", "/panel/phones", nil, 200); path != "/panel/login" {
		t.Fatal("la sesión sobrevive a su llave")
	}

	b.login()
	b.do("POST", "/panel/logout", url.Values{}, 200)
	if path, _ := b.do("GET", "/panel/", nil, 200); path != "/panel/login" {
		t.Fatal("la sesión sobrevive a la salida")
	}
	if strings.Contains(w.logs.String(), "secreto") || strings.Contains(w.logs.String(), "5512345678") {
		t.Fatal("el log incluye contenido o números")
	}
}

func TestPanelPages(t *testing.T) {
	w := start(t)
	b := w.browser()
	b.login()
	_, body := b.do("GET", "/panel/", nil, 200)
	b.contains(body, "Todavía no hay mensajes")
	_, body = b.do("GET", "/panel/phones", nil, 200)
	b.contains(body, "Sin conexión", "Nunca")

	id := w.failed("<script>alert(1)</script>")
	w.ok(w.st.AddInbound(t.Context(), w.phoneID, proto.Inbound{ID: "in", From: "BANCO/MX", Content: "clave 1", At: core.FromTime(time.Now())}))
	zero := 0
	w.ok(w.st.Heartbeat(t.Context(), w.phoneID, proto.Heartbeat{
		Battery: &zero, Signal: &zero, Network: "wifi", SIMs: []proto.SIM{{ID: 3, Slot: 1, Carrier: "DIRI"}}, AppVersion: "1.0.0",
	}))

	_, body = b.do("GET", "/panel/", nil, 200)
	b.contains(body, "BANCO/MX", "/panel/conversations/BANCO%2FMX", "525512345678", "&lt;script&gt;")
	if strings.Contains(body, "<script>alert") {
		t.Fatal("el contenido no está escapado")
	}
	_, body = b.do("GET", "/panel/conversations/BANCO%2FMX", nil, 200)
	b.contains(body, "clave 1")
	_, body = b.do("GET", "/panel/conversations/+525512345678", nil, 200)
	b.contains(body, "Falló", "/panel/messages/"+id)
	b.do("GET", "/panel/conversations/5599999999", nil, 404)
	_, body = b.do("GET", "/panel/phones", nil, 200)
	b.contains(body, "En línea", "0 %", "0 de 4", "DIRI (id 3)", "Wi-Fi")

	_, body = b.do("GET", "/panel/messages?status=failed&to=5512345678", nil, 200)
	b.contains(body, id, "El teléfono no tenía señal", `value="failed" selected`)
	_, body = b.do("GET", "/panel/messages?status=delivered", nil, 200)
	b.contains(body, "No hay mensajes con esos filtros")
	b.do("GET", "/panel/messages?status=nada", nil, 400)
	b.do("GET", "/panel/messages?to=abc", nil, 422)
	b.do("GET", "/panel/messages?cursor=%21", nil, 400)
	b.do("GET", "/panel/messages/nada", nil, 404)

	for i, src := range regexp.MustCompile(`(?:src|href)="(/panel/static/[^"]+)"`).FindAllStringSubmatch(body, -1) {
		if _, s := b.do("GET", src[1], nil, 200); len(s) < 100 {
			t.Fatal(i, src[1])
		}
	}
}

func TestPanelPagination(t *testing.T) {
	w := start(t)
	b := w.browser()
	b.login()
	for range 60 {
		w.failed("x")
	}
	row := regexp.MustCompile(`<td><a href="/panel/messages/([^"]+)"`)
	next := regexp.MustCompile(`<a href="(\?[^"]+)">Más antiguos`)
	_, body := b.do("GET", "/panel/messages?status=failed", nil, 200)
	first := row.FindAllStringSubmatch(body, -1)
	link := next.FindStringSubmatch(body)
	if len(first) != 50 || link == nil {
		t.Fatal(len(first), link)
	}
	_, body = b.do("GET", "/panel/messages"+strings.ReplaceAll(link[1], "&amp;", "&"), nil, 200)
	if n := len(row.FindAllStringSubmatch(body, -1)); n != 10 || next.MatchString(body) || strings.Contains(body, "hx-get") {
		t.Fatal(n)
	}
	b.contains(body, `value="failed" selected`)
}

func TestPanelResend(t *testing.T) {
	w := start(t)
	b := w.browser()
	b.login()
	id := w.failed("otra vez")
	_, body := b.do("GET", "/panel/messages/"+id, nil, 200)
	b.contains(body, "Reenviar", "otra vez")
	first, _ := b.do("POST", "/panel/messages/"+id+"/resend", url.Values{}, 200)
	second, _ := b.do("POST", "/panel/messages/"+id+"/resend", url.Values{}, 200)
	if first == "/panel/messages/"+id || first != second {
		t.Fatal(first, second)
	}
	_, body = b.do("GET", "/panel/messages/"+id, nil, 200)
	b.contains(body, "Ya se reenvió", first)
	if strings.Contains(body, "<button>Reenviar") {
		t.Fatal("permite reenviar dos veces")
	}
	b.do("POST", first+"/resend", url.Values{}, 400) // aún está en cola
}
