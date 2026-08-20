package svckit

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecoverMiddleware(t *testing.T) {
	h := withMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}), "test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/x", nil)) // must not panic out of ServeHTTP
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestRequestIDMiddleware(t *testing.T) {
	var seen string
	h := withMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = RequestID(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}), "test")

	// Minted when absent; echoed on the response and visible in the context.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/x", nil))
	if got := rec.Header().Get("X-Request-Id"); got == "" || got != seen {
		t.Fatalf("minted id mismatch: header=%q ctx=%q", got, seen)
	}

	// An inbound id is preserved end-to-end.
	req := httptest.NewRequest("GET", "/x", nil)
	req.Header.Set("X-Request-Id", "abc123")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if seen != "abc123" || rec.Header().Get("X-Request-Id") != "abc123" {
		t.Fatalf("inbound id not preserved: ctx=%q header=%q", seen, rec.Header().Get("X-Request-Id"))
	}
}

func TestMiddlewareStreamingFlush(t *testing.T) {
	// A streaming handler that flushes must reach the real writer through the
	// status wrapper (via ResponseController/Flusher), or streams like
	// message.Subscribe would stall behind buffering.
	h := withMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rc := http.NewResponseController(w)
		_, _ = io.WriteString(w, "chunk1")
		if err := rc.Flush(); err != nil {
			t.Errorf("flush via ResponseController: %v", err)
		}
		_, _ = io.WriteString(w, "chunk2")
	}), "test")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/stream", nil))
	if body := rec.Body.String(); !strings.Contains(body, "chunk1") || !strings.Contains(body, "chunk2") {
		t.Fatalf("streamed body = %q", body)
	}
	if !rec.Flushed {
		t.Fatal("expected the underlying writer to be flushed")
	}
}
