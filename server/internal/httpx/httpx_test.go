package httpx

import (
	"log/slog"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"testing"

	"github.com/aprendomx/smsgate/server/internal/store"
)

var local = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}

func TestClientIP(t *testing.T) {
	for _, c := range []struct{ remote, xff, want string }{
		{"127.0.0.1:5", "1.2.3.4", "1.2.3.4"},
		{"127.0.0.1:5", "9.9.9.9, 1.2.3.4", "1.2.3.4"}, // lo anterior lo pudo inventar el cliente
		{"127.0.0.1:5", "", "127.0.0.1"},
		{"127.0.0.1:5", "basura", "127.0.0.1"},
		{"8.8.8.8:5", "1.2.3.4", "8.8.8.8"},
		{"127.0.0.1:5", "2001:db8:1:2:3:4:5:6", "2001:db8:1:2::"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := ClientIP(r, local).String(); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

func TestAuthLimit(t *testing.T) {
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "t.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	_, key, _ := st.AddAPIKey(t.Context(), "k", "read")
	a := &Auth{Store: st, Log: slog.New(slog.DiscardHandler), Proxies: local}
	try := func(ip, token, perm string) int {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "127.0.0.1:1"
		r.Header.Set("X-Forwarded-For", ip)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		_, err := a.APIKey(w, r, perm)
		if err == nil {
			return 200
		}
		code, _ := Describe(a.Log, err)
		return code
	}
	if c := try("1.1.1.1", key, "read"); c != 200 {
		t.Fatal(c)
	}
	if c := try("1.1.1.1", key, "send"); c != 403 {
		t.Fatal(c)
	}
	for range maxFailures {
		if c := try("1.1.1.1", "sgk_mala", "read"); c != 401 {
			t.Fatal(c)
		}
	}
	if c := try("1.1.1.1", key, "read"); c != 429 {
		t.Fatal(c)
	}
	if c := try("2.2.2.2", key, "read"); c != 200 {
		t.Fatal(c)
	}
}
