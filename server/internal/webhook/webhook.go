// Package webhook firma y entrega los eventos a los destinos configurados.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/aprendomx/smsgate/server/internal/core"
	"github.com/aprendomx/smsgate/server/internal/store"
)

const (
	timeout    = 5 * time.Second
	batch      = 16
	keepFor    = 30 * 24 * time.Hour
	purgeEvery = time.Hour
)

// Esperas entre intentos: 8 intentos en unas 23 h.
var backoff = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 3 * time.Hour, 7 * time.Hour, 12 * time.Hour}

// Sign calcula el valor de X-Smsgate-Signature.
func Sign(secret, timestamp string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(timestamp + "."))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// errBlocked indica un destino no público.
var errBlocked = errors.New("el destino no es una dirección pública")

var blocked = func() (out []netip.Prefix) {
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		// IPv6 que puede encapsular o traducir a IPv4, documentación y site-local.
		"::/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "fec0::/10",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// Public indica si una IP es una dirección pública de internet.
func Public(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// CheckURL valida una URL al darla de alta.
func CheckURL(ctx context.Context, raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return core.Errorf("invalid_request", "URL inválida")
	}
	if allowPrivate {
		return nil
	}
	if u.Scheme != "https" {
		return core.Errorf("invalid_request", "la URL debe ser https")
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil {
		return core.Errorf("invalid_request", "no se pudo resolver el host")
	}
	for _, ip := range ips {
		if !Public(ip) {
			return core.Errorf("invalid_request", "%s", errBlocked)
		}
	}
	return nil
}

// Sender hace las peticiones HTTP.
type Sender struct {
	client       *http.Client
	allowPrivate bool
}

// NewSender crea un Sender que solo conecta con IPs públicas, salvo allowPrivate.
func NewSender(allowPrivate bool) *Sender {
	d := &net.Dialer{Timeout: timeout}
	if !allowPrivate {
		// Se revisa la IP ya resuelta, justo antes de conectar: un DNS que cambia
		// después de la validación inicial no sirve para saltársela.
		d.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !Public(ap.Addr()) {
				return errBlocked
			}
			return nil
		}
	}
	return &Sender{allowPrivate: allowPrivate, client: &http.Client{
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			Proxy: nil, DialContext: d.DialContext, ForceAttemptHTTP2: true,
			TLSHandshakeTimeout: timeout, IdleConnTimeout: 30 * time.Second, MaxIdleConnsPerHost: 2,
		},
	}}
}

// Send hace un intento. Retry queda en 0 si el fallo es definitivo.
func (s *Sender) Send(ctx context.Context, target, secret string, body []byte, attempts int) store.Attempt {
	retry := time.Duration(0)
	if attempts < len(backoff) {
		retry = backoff[attempts]
	}
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "https" && !s.allowPrivate) {
		return store.Attempt{Err: "URL no permitida"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return store.Attempt{Err: "URL inválida"}
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "smsgate")
	req.Header.Set("X-Smsgate-Timestamp", ts)
	req.Header.Set("X-Smsgate-Signature", Sign(secret, ts, body))
	res, err := s.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // url.Error incluye la URL, que puede llevar un secreto
			err = ue.Err
		}
		return store.Attempt{Err: err.Error(), Retry: retry}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	_ = res.Body.Close()
	a := store.Attempt{Code: res.StatusCode}
	switch c := res.StatusCode; {
	case c >= 200 && c < 300:
		a.OK = true
		return a
	case c >= 500, c == http.StatusRequestTimeout, c == http.StatusTooManyRequests:
		a.Retry = retry
	}
	a.Err = fmt.Sprintf("HTTP %d", res.StatusCode)
	return a
}

// Run entrega los eventos pendientes hasta que termine ctx.
func (s *Sender) Run(ctx context.Context, st *store.Store, log *slog.Logger) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var purged time.Time
	for {
		if time.Since(purged) > purgeEvery {
			purged = time.Now()
			if err := st.PurgeDeliveries(ctx, keepFor); err != nil && ctx.Err() == nil {
				log.Error("limpiar entregas", "err", err)
			}
		}
		for {
			n, err := s.deliverDue(ctx, st, log)
			if err != nil && ctx.Err() == nil {
				log.Error("entregar webhooks", "err", err)
			}
			if err != nil || n < batch {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Sender) deliverDue(ctx context.Context, st *store.Store, log *slog.Logger) (int, error) {
	due, err := st.DueDeliveries(ctx, batch)
	if err != nil {
		return 0, err
	}
	errs := make([]error, len(due))
	var wg sync.WaitGroup
	for i, d := range due {
		wg.Go(func() {
			a := s.Send(ctx, d.URL, d.Secret, d.Body, d.Attempts)
			if ctx.Err() != nil && !a.OK {
				return // el servidor se está apagando: no cuenta como intento
			}
			log.Info("webhook", "webhook", d.WebhookID, "event", d.Event, "ok", a.OK, "code", a.Code, "attempt", d.Attempts+1)
			errs[i] = st.FinishAttempt(context.WithoutCancel(ctx), d.ID, a)
		})
	}
	wg.Wait()
	return len(due), errors.Join(errs...)
}
