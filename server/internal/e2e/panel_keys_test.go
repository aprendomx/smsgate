package e2e

import (
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/aprendomx/smsgate/server/internal/store"
)

func TestPanelKeys(t *testing.T) {
	w := start(t)
	ctx := t.Context()
	b := w.browser()
	self := b.login()
	two, _, err := w.st.AddPhone(ctx, "dos", "")
	w.ok(err)

	_, body := b.do("GET", "/panel/keys", nil, 200)
	b.contains(body, "(esta sesión)", "Todos", "Nueva API key", `value="`+two+`"`)

	// Crear: la llave se muestra una vez y funciona en la API.
	_, body = b.do("POST", "/panel/keys", url.Values{"name": {"facturación"}, "perm": {"send", "read"}, "phone": {two}}, 201)
	key := regexp.MustCompile(`<code id="new-key">(sgk_[^<]+)</code>`).FindStringSubmatch(body)
	if key == nil {
		t.Fatal(body)
	}
	b.contains(body, "facturación", "Enviar, Leer", ">dos<")
	keys, err := w.st.APIKeys(ctx)
	w.ok(err)
	var id string
	for _, k := range keys {
		if k.Name == "facturación" {
			id = k.ID
		}
	}
	w.key = key[1]
	if l := w.call("GET", "/v1/phones", "", 200)["phones"].([]any); len(l) != 1 {
		t.Fatal(l)
	}
	if _, again := b.do("GET", "/panel/keys", nil, 200); strings.Contains(again, key[1]) {
		t.Fatal("la llave se vuelve a mostrar")
	}

	// Errores del formulario: se conserva lo escrito.
	_, body = b.do("POST", "/panel/keys", url.Values{"name": {"mala"}, "perm": {"admin"}, "phone": {two}}, 400)
	b.contains(body, "Una llave admin ve todos los teléfonos", `value="mala"`)
	_, body = b.do("POST", "/panel/keys", url.Values{"name": {"sin permisos"}}, 400)
	b.contains(body, "Elige al menos un permiso")

	// Editar: quitar el teléfono y el permiso de envío.
	_, body = b.do("GET", "/panel/keys/"+id, nil, 200)
	b.contains(body, `value="send" checked`, `value="`+two+`" checked`, "Revocar")
	if path, _ := b.do("POST", "/panel/keys/"+id, url.Values{"perm": {"read"}}, 200); path != "/panel/keys" {
		t.Fatal(path)
	}
	k, err := w.st.APIKey(ctx, id)
	w.ok(err)
	if len(k.Phones) != 0 || strings.Join(k.Perms, ",") != "read" {
		t.Fatalf("%+v", k)
	}
	w.call("POST", "/v1/messages", `{"to":"5512345678","content":"x"}`, 403)

	// La llave de la sesión no se puede revocar ni perder admin.
	_, body = b.do("POST", "/panel/keys/"+self, url.Values{"perm": {"read"}}, 422)
	b.contains(body, "No puedes quitarle admin")
	b.do("POST", "/panel/keys/"+self+"/revoke", url.Values{}, 400)
	b.do("POST", "/panel/keys/nada", url.Values{"perm": {"read"}}, 404)

	if path, _ := b.do("POST", "/panel/keys/"+id+"/revoke", url.Values{}, 200); path != "/panel/keys" {
		t.Fatal(path)
	}
	w.call("GET", "/v1/phones", "", 401)
	_, body = b.do("GET", "/panel/keys", nil, 200)
	b.contains(body, "Revocadas", "facturación")
	b.do("GET", "/panel/keys/"+id, nil, 404)

	// Quitarle admin desde otra sesión cierra la de esa llave.
	other := w.browser()
	otherID := other.login()
	w.ok(w.st.UpdateAPIKey(ctx, otherID, store.PermRead, nil))
	if path, _ := other.do("GET", "/panel/", nil, 200); path != "/panel/login" {
		t.Fatal("la sesión sigue sin admin")
	}
	if strings.Contains(w.logs.String(), key[1]) {
		t.Fatal("la llave quedó en el log")
	}
}
