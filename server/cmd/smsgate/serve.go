package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/aprendomx/smsgate/server/internal/api"
	"github.com/aprendomx/smsgate/server/internal/httpx"
	"github.com/aprendomx/smsgate/server/internal/phone"
	"github.com/aprendomx/smsgate/server/internal/webhook"
)

func (a *app) serve(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return errUsage
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: a.cfg.LogLevel}))
	auth := &httpx.Auth{Store: a.st, Log: log, Proxies: a.cfg.TrustedProxies}
	hub := phone.NewHub(a.st, auth, log, phone.Options{RatePerMin: a.cfg.RatePerMin})
	srv := &http.Server{
		Handler:           api.New(a.st, hub, auth, log, a.cfg.PublicURL),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      45 * time.Second, // mayor que la espera del long-polling
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	ln, err := net.Listen("tcp", a.cfg.Listen)
	if err != nil {
		return err
	}
	log.Info("servidor iniciado", "listen", ln.Addr().String())

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() { hub.Run(ctx) })
	wg.Go(func() { webhook.NewSender(a.cfg.AllowPrivate).Run(ctx, a.st, log) })
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()

	select {
	case <-ctx.Done():
		err = nil
	case err = <-failed:
	}
	log.Info("deteniendo servidor")
	cancel()
	sctx, done := context.WithTimeout(context.Background(), 10*time.Second)
	defer done()
	if serr := srv.Shutdown(sctx); serr != nil {
		err = errors.Join(err, serr)
	}
	wg.Wait()
	return err
}
