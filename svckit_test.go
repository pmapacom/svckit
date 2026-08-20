package svckit

import (
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"
)

func TestCallerID(t *testing.T) {
	type msg struct{}
	const uuid = "11111111-1111-1111-1111-111111111111"

	// Missing header → Unauthenticated.
	r := connect.NewRequest(&msg{})
	if _, err := CallerID(r); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("missing header: %v", err)
	}

	// A malformed (non-UUID) header is rejected, not trusted into a uuid column.
	for _, bad := range []string{"u-1", "not-a-uuid", uuid + "0", "11111111_1111_1111_1111_111111111111"} {
		br := connect.NewRequest(&msg{})
		br.Header().Set("X-User-Id", bad)
		if _, err := CallerID(br); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Fatalf("bad id %q: want Unauthenticated, got %v", bad, err)
		}
	}

	// A canonical UUID passes through unchanged.
	r.Header().Set("X-User-Id", uuid)
	id, err := CallerID(r)
	if err != nil || id != uuid {
		t.Fatalf("id=%q err=%v", id, err)
	}
}

// TestInternalErrHidesDetail pins that raw storage errors don't cross the RPC
// boundary — the client sees a generic message, not SQL/constraint text.
func TestInternalErrHidesDetail(t *testing.T) {
	raw := errors.New(`pq: duplicate key value violates unique constraint "users_email_key"`)
	err := InternalErr(raw)
	if connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("code = %v", connect.CodeOf(err))
	}
	if got := err.Error(); strings.Contains(got, "users_email_key") || strings.Contains(got, "pq:") {
		t.Fatalf("leaked storage detail to client: %q", got)
	}
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u@h/db")
	c, err := ConfigFromEnv("DEMO")
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTPAddr != ":8080" || c.DatabaseURL != "postgres://u@h/db" {
		t.Fatalf("config = %+v", c)
	}

	t.Setenv("DEMO_HTTP_ADDR", ":9100")
	if c, _ := ConfigFromEnv("DEMO"); c.HTTPAddr != ":9100" {
		t.Errorf("override HTTPAddr = %q", c.HTTPAddr)
	}

	t.Setenv("DATABASE_URL", "")
	if _, err := ConfigFromEnv("DEMO"); err == nil {
		t.Error("expected error when DATABASE_URL is unset")
	}
}
