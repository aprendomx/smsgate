package webhook

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/proto"
	"github.com/aprendomx/smsgate/server/internal/store"
)

func TestSignVector(t *testing.T) { // el mismo de docs/api.md
	got := Sign("whsec_prueba", "1765389731", []byte(`{"id":"evt_1","type":"message.received"}`))
	doc, err := os.ReadFile("../../../docs/api.md")
	if err != nil || !strings.Contains(string(doc), "firma:     "+got) {
		t.Fatalf("%s no coincide con docs/api.md (%v)", got, err)
	}
}

func TestPublic(t *testing.T) {
	for _, s := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111", "::ffff:8.8.8.8"} {
		if !Public(netip.MustParseAddr(s)) {
			t.Errorf("%s es pública", s)
		}
	}
	for _, s := range []string{"127.0.0.1", "10.0.0.1", "172.16.3.4", "192.168.1.1", "169.254.169.254", "100.64.0.1",
		"0.0.0.0", "224.0.0.1", "255.255.255.255", "::1", "::", "fe80::1", "fe80::1%en0", "fd00::1", "ff02::1",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::127.0.0.1", "64:ff9b::7f00:1", "2002:7f00:1::", "2001:db8::1"} {
		if Public(netip.MustParseAddr(s)) {
			t.Errorf("%s no es pública", s)
		}
	}
}

func TestCheckURL(t *testing.T) {
	ctx := context.Background()
	for _, u := range []string{"https://127.0.0.1/x", "https://localhost/x", "https://[::1]/", "https://10.1.2.3",
		"http://1.1.1.1/", "ftp://1.1.1.1", "https://u:p@1.1.1.1/", "https://", "x"} {
		if CheckURL(ctx, u, false) == nil {
			t.Errorf("%s debía rechazarse", u)
		}
	}
	if err := CheckURL(ctx, "https://1.1.1.1/x", false); err != nil {
		t.Error(err)
	}
	if err := CheckURL(ctx, "http://127.0.0.1:9/x", true); err != nil {
		t.Error(err)
	}
}

func TestDialBlocksPrivate(t *testing.T) {
	hit := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer srv.Close()
	a := NewSender(false).Send(context.Background(), srv.URL, "s", []byte("{}"), 0)
	if a.OK || hit || !strings.Contains(a.Err, errBlocked.Error()) {
		t.Fatalf("%+v hit=%v", a, hit)
	}
}

func TestSendOutcomes(t *testing.T) {
	code := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-Smsgate-Signature") != Sign("s", r.Header.Get("X-Smsgate-Timestamp"), b) {
			t.Error("firma inválida")
		}
		w.Header().Set("Location", "/otra")
		w.WriteHeader(code)
	}))
	defer srv.Close()
	s := NewSender(true)
	for _, c := range []struct {
		code, attempts int
		ok             bool
		retry          time.Duration
	}{
		{204, 0, true, 0}, {500, 0, false, time.Minute}, {429, 6, false, 12 * time.Hour}, {503, 7, false, 0},
		{400, 0, false, 0}, {302, 0, false, 0},
	} {
		code = c.code
		if a := s.Send(context.Background(), srv.URL, "s", []byte("{}"), c.attempts); a.OK != c.ok || a.Retry != c.retry || a.Code != c.code {
			t.Errorf("%+v → %+v", c, a)
		}
	}
	srv.Close()
	if a := s.Send(context.Background(), srv.URL+"/secreto", "s", nil, 0); a.Retry != time.Minute || strings.Contains(a.Err, "secreto") {
		t.Errorf("%+v", a)
	}
}

func TestRunDelivers(t *testing.T) {
	got := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	done := make(chan struct{})
	go func() { NewSender(true).Run(ctx, st, slog.New(slog.DiscardHandler)); close(done) }()
	defer func() { cancel(); <-done }()
	if _, err := st.AddWebhook(ctx, srv.URL, store.EventReceived, false); err != nil {
		t.Fatal(err)
	}
	id, _, _ := st.AddPhone(ctx, "p", "")
	if err := st.AddInbound(ctx, id, proto.Inbound{ID: "x", From: "5512345678", Content: "OK", At: core.FromTime(time.Now())}); err != nil {
		t.Fatal(err)
	}
	select {
	case b := <-got:
		if !strings.Contains(b, `"type":"message.received"`) {
			t.Fatal(b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no llegó el webhook")
	}
}
