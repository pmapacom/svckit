package svckit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"
)

type ctxKey int

const requestIDKey ctxKey = iota

// RequestID returns the correlation id for the current request ("" if none).
func RequestID(ctx context.Context) string {
	v, _ := ctx.Value(requestIDKey).(string)
	return v
}

// withMiddleware wraps h with the standard cross-cutting layers, outermost
// first: recover (so a panic anywhere below becomes a logged 500, not a dropped
// connection), then request-id (correlation), then access logging. The service
// name is carried by the default slog logger (set in Serve).
func withMiddleware(h http.Handler, _ string) http.Handler {
	return recoverMW(requestIDMW(logMW(h)))
}

// recoverMW turns a handler panic into a logged 500 instead of a bare
// connection reset — the recovery the Connect handlers otherwise lack.
func recoverMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				slog.Error("panic recovered",
					"method", r.Method, "path", r.URL.Path,
					"request_id", RequestID(r.Context()),
					"panic", v, "stack", string(debug.Stack()))
				// Best effort: if the response hasn't started, send a 500. Mid-stream
				// this is a no-op (headers already sent) — the deferred recover still
				// keeps the process alive.
				w.WriteHeader(http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// requestIDMW echoes an inbound X-Request-Id or mints one, exposes it on the
// response, and carries it in the context for logs.
func requestIDMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if id == "" {
			id = newRequestID()
		}
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey, id)))
	})
}

// logMW logs one structured line per request: method, path, status, duration,
// correlation id. The status wrapper implements Unwrap so http.ResponseController
// (and thus Connect's streaming flush) reaches the real writer unimpeded.
func logMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		slog.Info("request",
			"method", r.Method, "path", r.URL.Path, "status", rec.status,
			"dur_ms", time.Since(start).Milliseconds(), "request_id", RequestID(r.Context()))
	})
}

// statusRecorder captures the response status while staying transparent to
// streaming: Unwrap lets http.ResponseController reach the underlying writer's
// Flush/Hijack, and Flush is forwarded for older code paths.
type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wrote {
		s.status = code
		s.wrote = true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	s.wrote = true
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func newRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "unknown"
	}
	return hex.EncodeToString(b[:])
}
