// Package api implementa la API pública de docs/api.md.
package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/httpx"
	"github.com/aprendomx/smsgate/server/internal/panel"
	"github.com/aprendomx/smsgate/server/internal/phone"
	"github.com/aprendomx/smsgate/server/internal/store"
)

const maxBody = 64 << 10

type api struct {
	store *store.Store
	hub   *phone.Hub
	auth  *httpx.Auth
	log   *slog.Logger
}

// New arma el handler con todas las rutas del servidor.
// publicURL es la dirección del servidor que el panel pone en los QR de alta.
func New(st *store.Store, hub *phone.Hub, auth *httpx.Auth, log *slog.Logger, publicURL string) http.Handler {
	a := &api{st, hub, auth, log}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", a.health)
	mux.HandleFunc("GET /v1/phone/ws", hub.ServeWS)
	mux.HandleFunc("POST /v1/phone/poll", hub.ServePoll)
	mux.Handle("POST /v1/messages", a.with(store.PermSend, a.createMessages))
	mux.Handle("GET /v1/messages", a.with(store.PermRead, a.listMessages))
	mux.Handle("GET /v1/messages/{id}", a.with(store.PermRead, a.getMessage))
	mux.Handle("GET /v1/inbound", a.with(store.PermRead, a.listInbound))
	mux.Handle("GET /v1/inbound/{id}", a.with(store.PermRead, a.getInbound))
	mux.Handle("GET /v1/conversations/{number}", a.with(store.PermRead, a.conversation))
	mux.Handle("GET /v1/phones", a.with(store.PermRead, a.phones))
	mux.Handle("POST /send", a.legacy(store.PermSend, a.legacySend))
	mux.Handle("GET /jobs/{id}", a.legacy(store.PermRead, a.legacyJob))
	mux.Handle("/panel/", panel.New(st, hub, auth, log, publicURL))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteError(w, log, core.Errorf("not_found", "ruta inexistente"))
	})
	return a.logged(mux)
}

type handler func(w http.ResponseWriter, r *http.Request, k store.APIKey) error

func (a *api) with(perm string, h handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k, err := a.auth.APIKey(w, r, perm)
		if err == nil {
			err = h(w, r, k)
		}
		if err != nil {
			httpx.WriteError(w, a.log, err)
		}
	})
}

type recorder struct {
	http.ResponseWriter
	code int
}

func (r *recorder) WriteHeader(c int) {
	if r.code == 0 {
		r.code = c
	}
	r.ResponseWriter.WriteHeader(c)
}

// Unwrap permite que http.ResponseController llegue al writer original.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// logged registra la ruta como patrón, porque la URL puede incluir números.
func (a *api) logged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, rec := time.Now(), &recorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		level := slog.LevelInfo
		// Lo periódico, como las actualizaciones del panel con htmx, solo se ve en debug.
		if r.Pattern == "GET /health" || r.Pattern == "POST /v1/phone/poll" || r.Header.Get("HX-Request") != "" {
			level = slog.LevelDebug
		}
		a.log.Log(r.Context(), level, "http", "route", r.Pattern, "status", rec.code, "ms", time.Since(start).Milliseconds())
	})
}

func (a *api) health(w http.ResponseWriter, r *http.Request) {
	n, err := a.store.PhonesOnline(r.Context())
	if err != nil {
		httpx.WriteError(w, a.log, err)
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"ok": true, "phones_online": n})
}

// recipients acepta un string o una lista.
type recipients []string

func (t *recipients) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*t = recipients{s}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(t))
}

func (a *api) createMessages(w http.ResponseWriter, r *http.Request, k store.APIKey) error {
	var req struct {
		To        recipients `json:"to"`
		Content   string     `json:"content"`
		PhoneID   string     `json:"phone_id"`
		SIM       *int       `json:"sim"`
		RequestID string     `json:"request_id"`
	}
	if err := httpx.ReadJSON(w, r, maxBody, &req); err != nil {
		return err
	}
	acc, rej, err := a.store.CreateMessages(r.Context(), store.NewMessages{
		APIKeyID: k.ID, RequestID: req.RequestID, To: req.To, Content: req.Content, PhoneID: req.PhoneID, SIM: req.SIM,
		Phones: k.Phones,
	})
	if err != nil {
		return err
	}
	if len(acc) == 0 {
		httpx.WriteJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":    httpx.ErrorBody{Code: rej[0].Code, Message: "ningún destinatario aceptado"},
			"rejected": rej,
		})
		return nil
	}
	a.hub.Wake(acc[0].PhoneID)
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"messages": acc, "rejected": rej})
	return nil
}

func (a *api) getMessage(w http.ResponseWriter, r *http.Request, k store.APIKey) error {
	m, err := a.store.Message(r.Context(), r.PathValue("id"))
	if err == nil && !k.Sees(m.PhoneID) {
		err = store.ErrNotFound
	}
	if err == nil {
		httpx.WriteJSON(w, 200, m)
	}
	return err
}

func (a *api) listMessages(w http.ResponseWriter, r *http.Request, k store.APIKey) error {
	q := r.URL.Query()
	p, err := page(q)
	if err != nil {
		return err
	}
	f := store.MessageFilter{Status: core.Status(q.Get("status")), PhoneID: q.Get("phone_id"), Phones: k.Phones, Page: p}
	if f.Status != "" && !f.Status.Valid() {
		return core.Errorf("invalid_request", "status desconocido")
	}
	if to := q.Get("to"); to != "" {
		if f.To, err = number(to); err != nil {
			return err
		}
	}
	list, err := a.store.Messages(r.Context(), f)
	if err != nil {
		return err
	}
	list, next := store.Cut(list, p.Limit, func(m store.Message) store.Cursor { return store.Cursor{At: m.CreatedAt, ID: m.ID} })
	httpx.WriteJSON(w, 200, map[string]any{"messages": list, "next_cursor": next})
	return nil
}

func (a *api) getInbound(w http.ResponseWriter, r *http.Request, k store.APIKey) error {
	m, err := a.store.InboundByID(r.Context(), r.PathValue("id"))
	if err == nil && !k.Sees(m.PhoneID) {
		err = store.ErrNotFound
	}
	if err == nil {
		httpx.WriteJSON(w, 200, m)
	}
	return err
}

func (a *api) listInbound(w http.ResponseWriter, r *http.Request, k store.APIKey) error {
	p, err := page(r.URL.Query())
	if err != nil {
		return err
	}
	from := r.URL.Query().Get("from")
	if n, err := number(from); err == nil { // si no es un número, puede ser un remitente como TELCEL
		from = n
	}
	list, err := a.store.InboundList(r.Context(), from, k.Phones, p)
	if err != nil {
		return err
	}
	list, next := store.Cut(list, p.Limit, func(m store.Inbound) store.Cursor { return store.Cursor{At: m.ReceivedAt, ID: m.ID} })
	httpx.WriteJSON(w, 200, map[string]any{"inbound": list, "next_cursor": next})
	return nil
}

func (a *api) conversation(w http.ResponseWriter, r *http.Request, k store.APIKey) error {
	p, err := page(r.URL.Query())
	if err != nil {
		return err
	}
	n, err := core.NormalizeNumber(r.PathValue("number"))
	if err != nil {
		return err
	}
	out, err := a.store.IsOptedOut(r.Context(), n)
	if err != nil {
		return err
	}
	list, err := a.store.Conversation(r.Context(), n, k.Phones, p)
	if err != nil {
		return err
	}
	list, next := store.Cut(list, p.Limit, func(i store.Item) store.Cursor { return store.Cursor{At: i.At, ID: i.ID} })
	slices.Reverse(list)
	httpx.WriteJSON(w, 200, map[string]any{"number": n, "opted_out": out, "items": list, "next_cursor": next})
	return nil
}

func (a *api) phones(w http.ResponseWriter, r *http.Request, k store.APIKey) error {
	list, err := a.store.Phones(r.Context(), false)
	list = slices.DeleteFunc(list, func(p store.Phone) bool { return !k.Sees(p.ID) })
	if err == nil {
		httpx.WriteJSON(w, 200, map[string]any{"phones": list})
	}
	return err
}

// number normaliza un número de la query, donde un "+" sin codificar llega como espacio.
func number(s string) (string, error) {
	if strings.HasPrefix(s, " ") {
		s = "+" + s[1:]
	}
	return core.NormalizeNumber(s)
}

// page lee la paginación. Pide un elemento de más para saber si hay otra página.
func page(q url.Values) (p store.Page, err error) {
	p.Limit = 50
	if v := q.Get("limit"); v != "" {
		if p.Limit, err = strconv.Atoi(v); err != nil || p.Limit < 1 || p.Limit > 200 {
			return p, core.Errorf("invalid_request", "limit debe estar entre 1 y 200")
		}
	}
	p.Limit++
	if v := q.Get("since"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return p, core.Errorf("invalid_request", "since debe ser una fecha RFC 3339")
		}
		p.Since = core.FromTime(t)
	}
	if v := q.Get("cursor"); v != "" {
		if p.Before, err = store.ParseCursor(v); err != nil {
			return p, err
		}
	}
	return p, nil
}
