// Package httpx reúne la autenticación y las respuestas comunes a la API y al teléfono.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/store"
)

var httpStatus = map[string]int{
	"invalid_request": 400, "unauthorized": 401, "forbidden": 403, "not_found": 404,
	"request_id_conflict": 409, "no_phone": 409, "session_replaced": 409, "body_too_large": 413,
	"invalid_number": 422, "opted_out": 422, "too_many_attempts": 429,
}

// WriteJSON escribe una respuesta JSON.
func WriteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// ErrorBody es el cuerpo de los errores.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Describe traduce un error a HTTP. Los errores internos se registran sin exponer detalles.
func Describe(log *slog.Logger, err error) (int, ErrorBody) {
	var ce *core.Error
	if errors.As(err, &ce) && httpStatus[ce.Code] != 0 {
		return httpStatus[ce.Code], ErrorBody{ce.Code, ce.Msg}
	}
	if !errors.Is(err, context.Canceled) {
		log.Error("error interno", "err", err)
	}
	return http.StatusInternalServerError, ErrorBody{"internal", "error interno"}
}

// WriteError responde con un error.
func WriteError(w http.ResponseWriter, log *slog.Logger, err error) {
	code, body := Describe(log, err)
	WriteJSON(w, code, map[string]any{"error": body})
}

// ReadJSON lee un body JSON de tamaño limitado.
func ReadJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) error {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(v)
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return core.Errorf("body_too_large", "el body excede %d bytes", limit)
	} else if err != nil {
		return core.Errorf("invalid_request", "JSON inválido")
	}
	return nil
}

const (
	maxFailures = 10
	failWindow  = 5 * time.Minute
	maxTracked  = 10_000
)

// Auth valida credenciales y limita los intentos fallidos por IP.
type Auth struct {
	Store   *store.Store
	Log     *slog.Logger
	Proxies []netip.Prefix

	mu    sync.Mutex
	fails map[netip.Addr][]time.Time
}

// Phone autentica a un teléfono. Si falla, ya escribió la respuesta.
func (a *Auth) Phone(w http.ResponseWriter, r *http.Request) (store.Phone, bool) {
	p, err := check(a, w, r, bearer(r), core.PhoneTokenPrefix, a.Store.PhoneByToken)
	if err != nil {
		WriteError(w, a.Log, err)
	}
	return p, err == nil
}

// APIKey autentica una llave y exige un permiso. Si falla, solo escribe cabeceras:
// quien llama responde con el error.
func (a *Auth) APIKey(w http.ResponseWriter, r *http.Request, perm string) (store.APIKey, error) {
	return a.Key(w, r, bearer(r), perm)
}

// Key valida una llave que no viene en Authorization, con las reglas de APIKey.
func (a *Auth) Key(w http.ResponseWriter, r *http.Request, key, perm string) (store.APIKey, error) {
	k, err := check(a, w, r, key, core.APIKeyPrefix, a.Store.APIKeyByToken)
	if err == nil && !k.Can(perm) {
		err = core.Errorf("forbidden", "la llave no tiene el permiso %s", perm)
	}
	return k, err
}

func bearer(r *http.Request) string {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return token
}

func check[T any](a *Auth, w http.ResponseWriter, r *http.Request, token, prefix string,
	find func(context.Context, string) (T, error),
) (T, error) {
	var zero T
	ip := ClientIP(r, a.Proxies)
	if wait := a.blocked(ip); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		return zero, core.Errorf("too_many_attempts", "demasiados intentos fallidos")
	}
	err := error(store.ErrNotFound)
	v := zero
	if strings.HasPrefix(token, prefix) {
		v, err = find(r.Context(), token)
	}
	if errors.Is(err, store.ErrNotFound) {
		a.fail(ip)
		a.Log.Warn("autenticación fallida", "ip", ip)
		w.Header().Set("WWW-Authenticate", "Bearer")
		return zero, core.Errorf("unauthorized", "credencial inválida")
	}
	return v, err
}

func recent(ts []time.Time) []time.Time {
	for len(ts) > 0 && time.Since(ts[0]) > failWindow {
		ts = ts[1:]
	}
	return ts
}

func (a *Auth) blocked(ip netip.Addr) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	ts := recent(a.fails[ip])
	if len(ts) < maxFailures {
		return 0
	}
	return failWindow - time.Since(ts[0])
}

func (a *Auth) fail(ip netip.Addr) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fails == nil {
		a.fails = map[netip.Addr][]time.Time{}
	}
	if len(a.fails) >= maxTracked {
		for k, ts := range a.fails {
			if len(recent(ts)) == 0 {
				delete(a.fails, k)
			}
		}
		if len(a.fails) >= maxTracked { // ataque distribuido: se acota la memoria
			clear(a.fails)
		}
	}
	a.fails[ip] = append(recent(a.fails[ip]), time.Now())
}

// ClientIP devuelve la IP del cliente. X-Forwarded-For solo cuenta si la
// conexión viene de un proxy de confianza, y solo su último valor. En IPv6 se
// agrupa por /64, porque un cliente suele controlar la red completa.
func ClientIP(r *http.Request, proxies []netip.Prefix) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, _ := netip.ParseAddr(host)
	ip = ip.Unmap()
	for _, p := range proxies {
		if !p.Contains(ip) {
			continue
		}
		if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
			last := xff[len(xff)-1]
			last = strings.TrimSpace(last[strings.LastIndex(last, ",")+1:])
			if fwd, err := netip.ParseAddr(last); err == nil {
				ip = fwd.Unmap()
			}
		}
		break
	}
	if ip.Is6() {
		if p, err := ip.WithZone("").Prefix(64); err == nil {
			return p.Addr()
		}
	}
	return ip
}
