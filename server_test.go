package svckit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReadyHandler(t *testing.T) {
	call := func(h http.HandlerFunc) int {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("GET", "/readyz", nil))
		return rec.Code
	}

	// No check registered → always ready.
	if got := call(readyHandler(nil)); got != http.StatusOK {
		t.Fatalf("nil check: %d, want 200", got)
	}
	// Passing check → 200.
	if got := call(readyHandler(func(context.Context) error { return nil })); got != http.StatusOK {
		t.Fatalf("passing check: %d, want 200", got)
	}
	// Failing check (e.g. DB unreachable) → 503, so traffic is held off.
	if got := call(readyHandler(func(context.Context) error { return errors.New("db down") })); got != http.StatusServiceUnavailable {
		t.Fatalf("failing check: %d, want 503", got)
	}
}
