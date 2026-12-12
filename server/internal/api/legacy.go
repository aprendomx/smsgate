package api

import (
	"net/http"
	"strings"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/httpx"
	"github.com/aprendomx/smsgate/server/internal/store"
)

// Este archivo conserva la API del prototipo, reference/smsd.py.

const (
	legacyMaxBody    = 256 << 10
	legacyTimeLayout = "2006-01-02T15:04:05" // hora local sin zona
)

// legacy es como with, pero los errores son un string.
func (a *api) legacy(perm string, h handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k, err := a.auth.APIKey(w, r, perm)
		if err == nil {
			err = h(w, r, k)
		}
		if err != nil {
			code, body := httpx.Describe(a.log, err)
			httpx.WriteJSON(w, code, map[string]any{"error": body.Message})
		}
	})
}

// legacyNumber ignora cualquier carácter que no sea dígito o "+", como el prototipo.
func legacyNumber(raw string) (string, error) {
	n, err := core.NormalizeNumber(strings.Map(func(r rune) rune {
		if r == '+' || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, raw))
	if err != nil {
		return "", core.Errorf("invalid_request", "número inválido: '%s'", raw)
	}
	return n, nil
}

func (a *api) legacySend(w http.ResponseWriter, r *http.Request, k store.APIKey) error {
	var req struct {
		To      recipients `json:"to"`
		Message string     `json:"message"`
	}
	if err := httpx.ReadJSON(w, r, legacyMaxBody, &req); err != nil {
		return err
	}
	req.Message = strings.TrimSpace(req.Message)
	if len(req.To) == 0 || (len(req.To) == 1 && req.To[0] == "") || req.Message == "" {
		return core.Errorf("invalid_request", "faltan 'to' y/o 'message'")
	}
	to := make([]string, len(req.To))
	for i, raw := range req.To { // se validan todos antes de encolar
		n, err := legacyNumber(raw)
		if err != nil {
			return err
		}
		to[i] = n
	}
	acc, rej, err := a.store.CreateMessages(r.Context(), store.NewMessages{APIKeyID: k.ID, To: to, Content: req.Message, Phones: k.Phones})
	if err != nil {
		return err
	}
	if len(acc) == 0 {
		return core.Errorf("invalid_request", "todos los destinatarios están dados de baja")
	}
	a.hub.Wake(acc[0].PhoneID)

	type job struct {
		ID string `json:"id"`
		To string `json:"to"`
	}
	ids := map[string]string{}
	for _, m := range acc {
		ids[m.To] = m.ID
	}
	jobs := []job{}
	for _, n := range to { // un número repetido repite su job
		if id := ids[n]; id != "" {
			jobs = append(jobs, job{id, n})
		}
	}
	res := map[string]any{"jobs": jobs}
	if len(rej) > 0 {
		res["rejected"] = rej
	}
	httpx.WriteJSON(w, http.StatusAccepted, res)
	return nil
}

func (a *api) legacyJob(w http.ResponseWriter, r *http.Request, k store.APIKey) error {
	m, err := a.store.Message(r.Context(), r.PathValue("id"))
	if err == nil && !k.Sees(m.PhoneID) {
		err = store.ErrNotFound
	}
	if err != nil {
		return err
	}
	local := func(t core.Time) string { return t.Std().Local().Format(legacyTimeLayout) }
	job := map[string]any{
		"id": m.ID, "to": m.To, "message": m.Content, "status": m.Status, "attempts": m.Attempts, "created": local(m.CreatedAt),
	}
	if m.Status == core.Dispatched {
		job["status"] = "submitted"
	}
	if m.DispatchedAt != nil {
		job["submitted"] = local(*m.DispatchedAt)
	}
	for name, at := range map[string]*core.Time{
		"sent": m.SentAt, "delivered": m.DeliveredAt, "failed": m.FailedAt, "expired": m.ExpiredAt,
	} {
		if at != nil {
			job[name] = at
		}
	}
	if m.Error != nil {
		job["error"] = *m.Error
	}
	httpx.WriteJSON(w, http.StatusOK, job)
	return nil
}
