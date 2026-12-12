package panel

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/skip2/go-qrcode"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/proto"
	"github.com/aprendomx/smsgate/server/internal/store"
)

type phoneRow struct {
	store.Phone
	Cards []proto.SIM
}

type phonesView struct {
	Phones []phoneRow
	Name   string
	Number string
	Error  string
}

func (p *panel) phonesPage(w http.ResponseWriter, r *http.Request, code int, v phonesView) error {
	list, err := p.store.Phones(r.Context(), false)
	if err != nil {
		return err
	}
	v.Phones = make([]phoneRow, len(list))
	for i, ph := range list {
		v.Phones[i].Phone = ph
		if err := json.Unmarshal(ph.SIMs, &v.Phones[i].Cards); err != nil {
			return err
		}
	}
	p.render(w, code, "phones", view{"phones", true, "", v})
	return nil
}

func (p *panel) phones(w http.ResponseWriter, r *http.Request, _ session) error {
	return p.phonesPage(w, r, http.StatusOK, phonesView{})
}

// pairView es la página con el QR de alta; se muestra una sola vez.
type pairView struct {
	ID, Name, URL, Token string
	QR                   template.HTML
	New                  bool
}

// pairPage muestra el QR que dejó addPhone o newPhoneToken, una sola vez.
func (p *panel) pairPage(w http.ResponseWriter, r *http.Request, _ session) error {
	id := r.PathValue("id")
	ph, err := p.activePhone(r, id)
	if err != nil {
		return err
	}
	pr, ok := p.pairings.take(r, id)
	if !ok {
		return core.Errorf("not_found", "este QR ya se mostró o caducó: genera otro con «Nuevo QR» en Teléfonos")
	}
	v := pairView{ID: id, Name: ph.Name, Token: pr.token, New: pr.isNew, URL: p.publicURL(r)}
	q, err := qrcode.New("smsgate://pair?"+url.Values{"url": {v.URL}, "token": {v.Token}}.Encode(), qrcode.Medium)
	if err != nil {
		return err
	}
	v.QR = svg(q.Bitmap())
	p.render(w, http.StatusOK, "pair", view{Tab: "phones", Data: v})
	return nil
}

func (p *panel) showPair(w http.ResponseWriter, r *http.Request, id, token string, isNew bool) error {
	p.pairings.put(r, id, token, isNew)
	http.Redirect(w, r, "/panel/phones/"+url.PathEscape(id)+"/pair", http.StatusSeeOther)
	return nil
}

func (p *panel) publicURL(r *http.Request) string {
	if p.public != "" {
		return p.public
	}
	scheme := "https"
	if isLocal(r) {
		scheme = "http"
	}
	return scheme + "://" + r.Host
}

// svg dibuja el QR como un solo path; la CSP permite SVG en línea.
func svg(bits [][]bool) template.HTML {
	var b strings.Builder
	n := len(bits)
	fmt.Fprintf(&b, `<svg class="qr" viewBox="0 0 %d %d" role="img" aria-label="Código QR de alta" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, n, n, n, n)
	for y, row := range bits {
		for x, on := range row {
			if on {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x, y)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return template.HTML(b.String()) // solo números: no hay texto del usuario
}

func (p *panel) addPhone(w http.ResponseWriter, r *http.Request, s session) error {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		return core.Errorf("invalid_request", "formulario inválido")
	}
	name, number := strings.TrimSpace(r.PostForm.Get("name")), strings.TrimSpace(r.PostForm.Get("number"))
	id, token, err := p.store.AddPhone(r.Context(), name, number)
	if err != nil {
		code, msg := describe(p, err)
		return p.phonesPage(w, r, code, phonesView{Name: name, Number: number, Error: msg})
	}
	p.log.Info("panel: teléfono dado de alta", "phone", id, "by", s.keyID)
	return p.showPair(w, r, id, token, true)
}

func (p *panel) newPhoneToken(w http.ResponseWriter, r *http.Request, s session) error {
	id := r.PathValue("id")
	if _, err := p.activePhone(r, id); err != nil {
		return err
	}
	token, err := p.store.RotatePhoneToken(r.Context(), id)
	if err != nil {
		return err
	}
	p.hub.Disconnect(id, "token cambiado")
	p.log.Info("panel: token de teléfono cambiado", "phone", id, "by", s.keyID)
	return p.showPair(w, r, id, token, false)
}

func (p *panel) revokePhone(w http.ResponseWriter, r *http.Request, s session) error {
	id := r.PathValue("id")
	if _, err := p.activePhone(r, id); err != nil {
		return err
	}
	if err := p.store.RevokePhone(r.Context(), id); err != nil {
		return err
	}
	p.hub.Disconnect(id, "revocado")
	p.log.Info("panel: teléfono revocado", "phone", id, "by", s.keyID)
	http.Redirect(w, r, "/panel/phones", http.StatusSeeOther)
	return nil
}

func (p *panel) activePhone(r *http.Request, id string) (store.Phone, error) {
	list, err := p.store.Phones(r.Context(), false)
	if err != nil {
		return store.Phone{}, err
	}
	for _, ph := range list {
		if ph.ID == id {
			return ph, nil
		}
	}
	return store.Phone{}, core.Errorf("not_found", "el teléfono no existe o está revocado")
}
