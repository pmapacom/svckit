package svckit

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// Option configures Serve.
type Option func(*serveConfig)

type serveConfig struct {
	ready func(context.Context) error
	stats func(context.Context) (map[string]int64, error)
}

// WithReadyCheck registers a readiness probe for /readyz (typically a DB ping).
// Without it /readyz is a constant 200, same as the /healthz liveness probe.
func WithReadyCheck(fn func(context.Context) error) Option {
	return func(c *serveConfig) { c.ready = fn }
}

// WithStats registers the service's domain counts, served as JSON at
// /internal/stats for the ops bot to pull and aggregate. Without it the endpoint
// returns an empty object.
func WithStats(fn func(context.Context) (map[string]int64, error)) Option {
	return func(c *serveConfig) { c.stats = fn }
}

// readyHandler builds the /readyz handler: 200 when ready is nil or returns nil,
// 503 (with the error logged) otherwise. The check is bounded by a short timeout.
func readyHandler(ready func(context.Context) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ready != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			if err := ready(ctx); err != nil {
				slog.Warn("readiness check failed", "err", err)
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("not ready"))
				return
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready"))
	}
}

// Serve runs the standard PMapa service HTTP server on addr: the caller
// registers its Connect handlers on the mux, Serve adds /healthz (liveness) and
// /readyz (readiness, if a check is registered), speaks HTTP/1.1 + unencrypted
// HTTP/2 (h2c prior-knowledge — TLS is terminated at the edge), logs each request
// as structured JSON, and shuts down gracefully on SIGINT/SIGTERM.
func Serve(name, addr string, register func(mux *http.ServeMux), opts ...Option) error {
	auth, err := loadServiceAuth(name)
	if err != nil {
		return fmt.Errorf("service authentication: %w", err)
	}
	var cfg serveConfig
	for _, o := range opts {
		o(&cfg)
	}

	// Structured JSON logging fanned out to stderr (all levels) and an in-memory
	// ring of WARN+ records the ops bot pulls via /internal/logz. slog.SetDefault
	// also routes the standard log package here, so log.Printf becomes structured.
	ring := newLogRing(500)
	slog.SetDefault(slog.New(multiHandler{
		slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}),
		slog.NewJSONHandler(ring, &slog.HandlerOptions{Level: slog.LevelWarn}),
	}).With("service", name))

	mux := http.NewServeMux()
	register(mux)

	// Internal (no gateway route): the ops bot pulls WARN+ log records newer than
	// its cursor. Bounded by the ring, so a long-gone error isn't re-sent.
	mux.HandleFunc("/internal/logz", func(w http.ResponseWriter, r *http.Request) {
		var since int64
		if s := r.URL.Query().Get("since"); s != "" {
			since, _ = strconv.ParseInt(s, 10, 64)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ring.since(since))
	})

	// Internal: the ops bot pulls this service's domain counts to aggregate into
	// its periodic report.
	mux.HandleFunc("/internal/stats", func(w http.ResponseWriter, r *http.Request) {
		counts := map[string]int64{}
		if cfg.stats != nil {
			c, err := cfg.stats(r.Context())
			if err != nil {
				slog.Warn("stats query failed", "err", err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			counts = c
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(counts)
	})

	// Liveness: the process is up. Constant 200.
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	// Readiness: dependencies (DB) are reachable. 503 until they are, so an
	// orchestrator holds traffic off a pod that can't serve.
	mux.HandleFunc("/readyz", readyHandler(cfg.ready))

	// Serve HTTP/1.1 and h2c so Connect unary and future streaming both work.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)

	srv := &http.Server{
		Addr:      addr,
		Handler:   withMiddleware(auth.wrap(mux), name),
		Protocols: protocols,
		// No Read/Write timeout: streams (message.Subscribe) are long-lived.
		// IdleTimeout only reaps idle keep-alive connections between requests.
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	// A failed ListenAndServe returns through errCh instead of log.Fatalf, so the
	// caller's deferred cleanup (db.Close, …) still runs.
	errCh := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	select {
	case err := <-errCh:
		return err
	case <-stop:
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
