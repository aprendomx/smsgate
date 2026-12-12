package e2e

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aprendomx/smsgate/server/internal/fakephone"
)

var pairToken = regexp.MustCompile(`<code id="pair-token">(sgp_[^<]+)</code>`)

func TestPanelPairing(t *testing.T) {
	w := start(t)
	b := w.browser()
	b.login()
	_, old := w.phone(fakephone.Options{})
	w.eventually("en línea", func() bool { return w.call("GET", "/health", "", 200)["phones_online"] == 1.0 })

	_, body := b.do("GET", "/panel/phones", nil, 200)
	b.contains(body, "Agregar teléfono", "Nuevo QR", "Revocar")

	// Alta: redirige a la página del QR, que se ve una sola vez.
	path, body := b.do("POST", "/panel/phones", url.Values{"name": {"bodega"}, "number": {"5512345678"}}, 200)
	if !strings.HasSuffix(path, "/pair") {
		t.Fatal(path)
	}
	b.contains(body, `<svg class="qr"`, "Teléfono dado de alta", `<code>`+w.srv.URL+`</code>`)
	tok := pairToken.FindStringSubmatch(body)
	if tok == nil {
		t.Fatal(body)
	}
	b.do("GET", path, nil, 404)
	_, body = b.do("POST", "/panel/phones", url.Values{"name": {"x"}, "number": {"123"}}, 422)
	b.contains(body, `value="x"`)

	// Nuevo QR: el teléfono conectado se desconecta y el token anterior deja de servir.
	id := w.phoneID
	_, body = b.do("POST", "/panel/phones/"+id+"/token", url.Values{}, 200)
	b.contains(body, "El token anterior ya no sirve")
	fresh := pairToken.FindStringSubmatch(body)
	select {
	case err := <-old:
		if err == nil {
			t.Fatal("terminó sin error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("el teléfono con el token anterior sigue conectado")
	}
	w.token = fresh[1]
	w.phone(fakephone.Options{})
	w.eventually("reconecta con el token nuevo", func() bool { return w.call("GET", "/health", "", 200)["phones_online"] == 1.0 })
	if strings.Contains(w.logs.String(), fresh[1]) || strings.Contains(w.logs.String(), tok[1]) {
		t.Fatal("un token quedó en el log")
	}

	// Revocar.
	if path, _ := b.do("POST", "/panel/phones/"+id+"/revoke", url.Values{}, 200); path != "/panel/phones" {
		t.Fatal(path)
	}
	w.eventually("desconectado", func() bool { return w.call("GET", "/health", "", 200)["phones_online"] == 0.0 })
	b.do("POST", "/panel/phones/"+id+"/token", url.Values{}, 404)
	_, body = b.do("GET", "/panel/phones", nil, 200)
	if strings.Contains(body, id) {
		t.Fatal("el revocado sigue en la lista")
	}
}
