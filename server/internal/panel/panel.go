// Package panel sirve el panel web de administración en /panel/.
package panel

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/httpx"
	"github.com/aprendomx/smsgate/server/internal/phone"
	"github.com/aprendomx/smsgate/server/internal/proto"
	"github.com/aprendomx/smsgate/server/internal/store"
)

//go:embed static templates
var files embed.FS

const (
	pageSize = 50
	csp      = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; " +
		"form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
)

type panel struct {
	store    *store.Store
	hub      *phone.Hub
	auth     *httpx.Auth
	log      *slog.Logger
	sessions sessions
	pages    map[string]*template.Template
}

// New arma el panel. Se entra con una API key que tenga el permiso admin.
func New(st *store.Store, hub *phone.Hub, auth *httpx.Auth, log *slog.Logger) http.Handler {
	p := &panel{store: st, hub: hub, auth: auth, log: log, pages: map[string]*template.Template{}}
	static, err := fs.Sub(files, "static")
	if err != nil {
		panic(err)
	}
	funcs := template.FuncMap{
		"asset": func(name string) (string, error) {
			b, err := fs.ReadFile(static, name)
			sum := sha256.Sum256(b)
			return "/panel/static/" + name + "?v=" + hex.EncodeToString(sum[:6]), err
		},
		"path":   url.PathEscape,
		"status": func(s core.Status) string { return statusNames[s] },
		"reason": reason,
		"short":  short,
		"perm":   func(p string) string { return permNames[p] },
		"has":    func(list []string, v string) bool { return slices.Contains(list, v) },
	}
	for _, name := range []string{"login", "error", "conversations", "conversation", "messages", "message", "phones", "keys", "key"} {
		p.pages[name] = template.Must(template.New("layout.html").Funcs(funcs).
			ParseFS(files, "templates/layout.html", "templates/access.html", "templates/"+name+".html"))
	}

	mux := http.NewServeMux()
	assets := http.StripPrefix("/panel/static/", http.FileServerFS(static))
	mux.HandleFunc("GET /panel/static/{file}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable") // la URL lleva el hash
		assets.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /panel/login", func(w http.ResponseWriter, _ *http.Request) { p.render(w, 200, "login", view{}) })
	mux.HandleFunc("POST /panel/login", p.login)
	mux.HandleFunc("POST /panel/logout", p.logout)
	mux.Handle("GET /panel/{$}", p.with(p.conversations))
	mux.Handle("GET /panel/conversations/{number}", p.with(p.conversation))
	mux.Handle("GET /panel/messages", p.with(p.messages))
	mux.Handle("GET /panel/messages/{id}", p.with(p.message))
	mux.Handle("POST /panel/messages/{id}/resend", p.with(p.resend))
	mux.Handle("GET /panel/phones", p.with(p.phones))
	mux.Handle("GET /panel/keys", p.with(p.keys))
	mux.Handle("POST /panel/keys", p.with(p.createKey))
	mux.Handle("GET /panel/keys/{id}", p.with(p.key))
	mux.Handle("POST /panel/keys/{id}", p.with(p.updateKey))
	mux.Handle("POST /panel/keys/{id}/revoke", p.with(p.revokeKey))
	mux.Handle("/panel/", p.with(func(http.ResponseWriter, *http.Request, session) error { return store.ErrNotFound }))

	sameOrigin := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		sameOrigin.ServeHTTP(w, r)
	})
}

// view son los datos de una página.
type view struct {
	Tab     string // sección activa; vacía si no hay sesión
	Refresh bool   // se actualiza sola
	Next    string // enlace a la página siguiente
	Data    any
}

func (p *panel) render(w http.ResponseWriter, code int, page string, v view) {
	var b bytes.Buffer
	if err := p.pages[page].Execute(&b, v); err != nil {
		p.log.Error("panel: plantilla", "page", page, "err", err)
		http.Error(w, "error interno", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = b.WriteTo(w)
}

type handler func(w http.ResponseWriter, r *http.Request, s session) error

// with exige una sesión cuya llave siga activa.
func (p *panel) with(h handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, ok := p.sessions.get(r)
		if ok {
			var err error
			if ok, err = p.store.APIKeyIsAdmin(r.Context(), s.keyID); err != nil {
				p.fail(w, err)
				return
			}
		}
		if !ok {
			if r.Header.Get("HX-Request") != "" { // con un 303, htmx no cambiaría de página
				w.Header().Set("HX-Redirect", "/panel/login")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, "/panel/login", http.StatusSeeOther)
			return
		}
		if err := h(w, r, s); err != nil {
			p.fail(w, err)
		}
	})
}

func (p *panel) fail(w http.ResponseWriter, err error) {
	code, body := httpx.Describe(p.log, err)
	p.render(w, code, "error", view{Tab: "error", Data: body.Message})
}

func httpxDescribe(p *panel, err error) (int, string) {
	code, body := httpx.Describe(p.log, err)
	return code, body.Message
}

func (p *panel) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	k, err := p.auth.Key(w, r, strings.TrimSpace(r.PostFormValue("key")), store.PermAdmin)
	if err != nil {
		code, body := httpx.Describe(p.log, err)
		p.render(w, code, "login", view{Data: body.Message})
		return
	}
	http.SetCookie(w, cookie(r, p.sessions.add(k.ID), sessionTTL))
	p.log.Info("panel: sesión iniciada", "api_key", k.ID, "ip", httpx.ClientIP(r, p.auth.Proxies))
	http.Redirect(w, r, "/panel/", http.StatusSeeOther)
}

func (p *panel) logout(w http.ResponseWriter, r *http.Request) {
	p.sessions.remove(r)
	http.SetCookie(w, cookie(r, "", -time.Second))
	http.Redirect(w, r, "/panel/login", http.StatusSeeOther)
}

func (p *panel) conversations(w http.ResponseWriter, r *http.Request, _ session) error {
	pg, err := page(r)
	if err != nil {
		return err
	}
	list, err := p.store.Threads(r.Context(), pg)
	if err != nil {
		return err
	}
	list, next := store.Cut(list, pg.Limit, func(t store.Thread) store.Cursor { return store.Cursor{At: t.Last.At, ID: t.Number} })
	p.render(w, 200, "conversations", view{"conversations", pg.Before == nil, nextURL(r, next), list})
	return nil
}

func (p *panel) conversation(w http.ResponseWriter, r *http.Request, _ session) error {
	pg, err := page(r)
	if err != nil {
		return err
	}
	number := r.PathValue("number") // puede ser un remitente como TELCEL
	if n, err := core.NormalizeNumber(number); err == nil {
		number = n
	}
	list, err := p.store.Conversation(r.Context(), number, nil, pg)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return core.Errorf("not_found", "no hay mensajes con ese número")
	}
	out, err := p.store.IsOptedOut(r.Context(), number)
	if err != nil {
		return err
	}
	list, next := store.Cut(list, pg.Limit, func(i store.Item) store.Cursor { return store.Cursor{At: i.At, ID: i.ID} })
	slices.Reverse(list)
	p.render(w, 200, "conversation", view{"conversations", pg.Before == nil, nextURL(r, next), map[string]any{
		"Number": number, "OptedOut": out, "Items": list,
	}})
	return nil
}

func (p *panel) messages(w http.ResponseWriter, r *http.Request, _ session) error {
	pg, err := page(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := store.MessageFilter{Status: core.Status(q.Get("status")), Page: pg}
	if f.Status != "" && !f.Status.Valid() {
		return core.Errorf("invalid_request", "estado desconocido")
	}
	to := strings.TrimSpace(q.Get("to"))
	if to != "" {
		if f.To, err = core.NormalizeNumber(to); err != nil {
			return err
		}
	}
	list, err := p.store.Messages(r.Context(), f)
	if err != nil {
		return err
	}
	list, next := store.Cut(list, pg.Limit, func(m store.Message) store.Cursor { return store.Cursor{At: m.CreatedAt, ID: m.ID} })
	p.render(w, 200, "messages", view{"messages", pg.Before == nil, nextURL(r, next), map[string]any{
		"List": list, "To": to, "Status": f.Status, "Statuses": statuses,
	}})
	return nil
}

func (p *panel) message(w http.ResponseWriter, r *http.Request, _ session) error {
	ctx := r.Context()
	m, err := p.store.Message(ctx, r.PathValue("id"))
	if err != nil {
		return err
	}
	events, err := p.store.MessageEvents(ctx, m.ID)
	if err != nil {
		return err
	}
	resent, err := p.store.ResentAs(ctx, m)
	if err != nil {
		return err
	}
	phones, err := p.store.Phones(ctx, true)
	if err != nil {
		return err
	}
	name := m.PhoneID
	if i := slices.IndexFunc(phones, func(ph store.Phone) bool { return ph.ID == m.PhoneID }); i >= 0 {
		name = phones[i].Name
	}
	p.render(w, 200, "message", view{"messages", !m.Status.Final(), "", map[string]any{
		"M": m, "Events": events, "Phone": name, "ResentAs": resent,
		"CanResend": resent == "" && (m.Status == core.Failed || m.Status == core.Expired),
	}})
	return nil
}

func (p *panel) resend(w http.ResponseWriter, r *http.Request, s session) error {
	m, err := p.store.Resend(r.Context(), s.keyID, r.PathValue("id"))
	if err != nil {
		return err
	}
	p.hub.Wake(m.PhoneID)
	p.log.Info("panel: reenvío", "api_key", s.keyID, "message", r.PathValue("id"), "new", m.ID)
	http.Redirect(w, r, "/panel/messages/"+url.PathEscape(m.ID), http.StatusSeeOther)
	return nil
}

func (p *panel) phones(w http.ResponseWriter, r *http.Request, _ session) error {
	list, err := p.store.Phones(r.Context(), false)
	if err != nil {
		return err
	}
	type row struct {
		store.Phone
		Cards []proto.SIM
	}
	rows := make([]row, len(list))
	for i, ph := range list {
		rows[i].Phone = ph
		if err := json.Unmarshal(ph.SIMs, &rows[i].Cards); err != nil {
			return err
		}
	}
	p.render(w, 200, "phones", view{"phones", true, "", rows})
	return nil
}

// page lee el cursor. Pide un elemento de más para saber si hay otra página.
func page(r *http.Request) (pg store.Page, err error) {
	pg.Limit = pageSize + 1
	if c := r.URL.Query().Get("cursor"); c != "" {
		pg.Before, err = store.ParseCursor(c)
	}
	return pg, err
}

func nextURL(r *http.Request, cursor *string) string {
	if cursor == nil {
		return ""
	}
	q := r.URL.Query()
	q.Set("cursor", *cursor)
	return "?" + q.Encode()
}
