package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"hgweb/internal/check"
	"hgweb/internal/config"
	"hgweb/internal/hongguo"
	"hgweb/internal/media"
	"hgweb/internal/store"
)

func Serve(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	client, mediaClient, err := check.Clients(check.Config{APIProxy: os.Getenv("OHG_API_PROXY"), MediaProxy: os.Getenv("OHG_MEDIA_PROXY"), SignerURL: os.Getenv("OHG_SIGNER_URL")})
	if err != nil {
		return err
	}
	db, err := store.Open(cfg.Data)
	if err != nil {
		return err
	}
	defer db.Close()
	src := hongguo.New(cfg, db, client)
	defer src.Close()
	gateway, err := media.New(cfg, src, mediaClient)
	if err != nil {
		return err
	}
	defer gateway.Close()
	app := &Server{media: gateway, cfg: cfg, db: db, source: src, pages: hongguo.NewPages(cfg, db, src)}
	srv := &http.Server{Addr: cfg.Addr, Handler: app.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32768}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			drain, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := srv.Shutdown(drain); err != nil {
				srv.Close()
				return err
			}
			return nil
		case err := <-done:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case <-ticker.C:
			app.pages.Sweep()
			src.Log()
			gateway.Log()
			slog.Info("runtime", "requests", app.requests.Swap(0), "db_errors", app.writeErrors.Swap(0))
		}
	}
}
