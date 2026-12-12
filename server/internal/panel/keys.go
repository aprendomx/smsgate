package panel

import (
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/store"
)

var permNames = map[string]string{
	store.PermSend: "Enviar", store.PermRead: "Leer", store.PermAdmin: "Admin",
}

// keyForm son los valores de un formulario de llave.
type keyForm struct {
	Name   string
	Perms  []string
	Phones []string
}

func readKeyForm(w http.ResponseWriter, r *http.Request) (keyForm, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		return keyForm{}, core.Errorf("invalid_request", "formulario inválido")
	}
	return keyForm{strings.TrimSpace(r.PostForm.Get("name")), r.PostForm["perm"], r.PostForm["phone"]}, nil
}

type keyRow struct {
	store.APIKey
	PhoneNames []string
}

type keysView struct {
	Active  []keyRow
	Revoked []keyRow
	Phones  []store.Phone // activos, para elegir
	Self    string        // llave de la sesión
	Form    keyForm
	Error   string
	Created *struct{ Name, Key string }
	Key     *keyRow // la que se edita
}

func (p *panel) keysView(r *http.Request, s session) (v keysView, err error) {
	keys, err := p.store.APIKeys(r.Context())
	if err != nil {
		return v, err
	}
	phones, err := p.store.Phones(r.Context(), true)
	if err != nil {
		return v, err
	}
	names := map[string]string{}
	for _, ph := range phones {
		names[ph.ID] = ph.Name
		if ph.RevokedAt != nil {
			names[ph.ID] += " (revocado)"
		} else {
			v.Phones = append(v.Phones, ph)
		}
	}
	for _, k := range keys {
		row := keyRow{APIKey: k}
		order := []string{store.PermSend, store.PermRead, store.PermAdmin}
		row.Perms = slices.DeleteFunc(order, func(p string) bool { return !slices.Contains(k.Perms, p) })
		for _, id := range k.Phones {
			row.PhoneNames = append(row.PhoneNames, names[id])
		}
		if k.RevokedAt == nil {
			v.Active = append(v.Active, row)
		} else {
			v.Revoked = append(v.Revoked, row)
		}
	}
	v.Self = s.keyID
	v.Form.Perms = []string{store.PermSend, store.PermRead}
	return v, nil
}

func (p *panel) keys(w http.ResponseWriter, r *http.Request, s session) error {
	v, err := p.keysView(r, s)
	if err == nil {
		p.render(w, 200, "keys", view{Tab: "keys", Data: v})
	}
	return err
}

func (p *panel) createKey(w http.ResponseWriter, r *http.Request, s session) error {
	f, err := readKeyForm(w, r)
	if err != nil {
		return err
	}
	v, err := p.keysView(r, s)
	if err != nil {
		return err
	}
	id, key, err := p.store.AddAPIKey(r.Context(), f.Name, strings.Join(f.Perms, ","), f.Phones...)
	if err != nil {
		code, body := describe(p, err)
		v.Form, v.Error = f, body
		p.render(w, code, "keys", view{Tab: "keys", Data: v})
		return nil
	}
	p.log.Info("panel: api key creada", "api_key", id, "by", s.keyID)
	if v, err = p.keysView(r, s); err != nil {
		return err
	}
	v.Created = &struct{ Name, Key string }{f.Name, key}
	p.render(w, http.StatusCreated, "keys", view{Tab: "keys", Data: v})
	return nil
}

func (p *panel) keyPage(w http.ResponseWriter, r *http.Request, s session, f *keyForm, problem string) error {
	v, err := p.keysView(r, s)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(v.Active, func(k keyRow) bool { return k.ID == r.PathValue("id") })
	if i < 0 {
		return core.Errorf("not_found", "la llave no existe o está revocada")
	}
	v.Key = &v.Active[i]
	v.Form = keyForm{v.Key.Name, v.Key.Perms, v.Key.Phones}
	code := 200
	if f != nil {
		v.Form, v.Error, code = *f, problem, http.StatusUnprocessableEntity
	}
	p.render(w, code, "key", view{Tab: "keys", Data: v})
	return nil
}

func (p *panel) key(w http.ResponseWriter, r *http.Request, s session) error {
	return p.keyPage(w, r, s, nil, "")
}

func (p *panel) updateKey(w http.ResponseWriter, r *http.Request, s session) error {
	f, err := readKeyForm(w, r)
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	if id == s.keyID && !slices.Contains(f.Perms, store.PermAdmin) {
		return p.keyPage(w, r, s, &f, "No puedes quitarle admin a la llave con la que entraste.")
	}
	if err := p.store.UpdateAPIKey(r.Context(), id, strings.Join(f.Perms, ","), f.Phones); err != nil {
		if err == store.ErrNotFound {
			return core.Errorf("not_found", "la llave no existe o está revocada")
		}
		_, msg := describe(p, err)
		return p.keyPage(w, r, s, &f, msg)
	}
	p.log.Info("panel: api key modificada", "api_key", id, "by", s.keyID)
	http.Redirect(w, r, "/panel/keys", http.StatusSeeOther)
	return nil
}

func (p *panel) revokeKey(w http.ResponseWriter, r *http.Request, s session) error {
	id := r.PathValue("id")
	if id == s.keyID {
		return core.Errorf("invalid_request", "no puedes revocar la llave con la que entraste")
	}
	if err := p.store.RevokeAPIKey(r.Context(), id); err != nil {
		return err
	}
	p.log.Info("panel: api key revocada", "api_key", id, "by", s.keyID)
	http.Redirect(w, r, "/panel/keys", http.StatusSeeOther)
	return nil
}

// describe da el código HTTP y el mensaje de un error para mostrarlo en un formulario.
func describe(p *panel, err error) (int, string) {
	code, body := httpxDescribe(p, err)
	if code >= 500 {
		return code, "No se pudo guardar. Revisa el log del servidor."
	}
	r, n := utf8.DecodeRuneInString(body)
	return code, string(unicode.ToUpper(r)) + body[n:] + "."
}
