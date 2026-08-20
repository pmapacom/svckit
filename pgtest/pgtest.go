// Package pgtest isolates each test package in its own Postgres schema.
//
// `go test ./...` runs different packages concurrently. When two DB-backed test
// packages of one module (typically internal/store and internal/service) share
// a single database, a TRUNCATE in one wipes rows the other is mid-test relying
// on — a failure that depends purely on timing, i.e. a flaky test. Giving each
// package its own schema removes the shared surface: unqualified table names
// resolve through the connection's search_path, so a TRUNCATE in schema A is
// invisible in schema B and the packages can run in parallel safely.
package pgtest

import (
	"context"
	"net/url"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
)

// resetOnce tracks which schemas this test binary has already reset, so the
// first SchemaURL call for a schema starts from an empty namespace while later
// calls in the same run keep it.
var (
	resetMu   sync.Mutex
	resetDone = map[string]bool{}
)

// SchemaURL ensures a schema named `schema` exists on the database at baseURL
// and returns a connection URL whose sessions default their search_path to it.
// Migrations run against the returned URL create their tables — and the
// schema_migrations bookkeeping — entirely inside that schema, so each caller
// gets a self-contained namespace.
//
// The FIRST call for a given schema within a test binary drops any leftover
// schema from a previous run, so every `go test` starts from an empty, freshly
// migrated state (tests that rely on fixed identifiers — e.g. OIDC subjects —
// would otherwise collide with rows persisted by an earlier run). Later calls
// keep the schema; per-test cleanup (TRUNCATE) stays the caller's job.
//
// Pass a fixed [a-z_] name unique to the calling package, e.g. "travel_store".
func SchemaURL(ctx context.Context, baseURL, schema string) (string, error) {
	admin, err := pgxpool.New(ctx, baseURL)
	if err != nil {
		return "", err
	}
	defer admin.Close()

	resetMu.Lock()
	first := !resetDone[schema]
	resetDone[schema] = true
	resetMu.Unlock()

	stmt := `CREATE SCHEMA IF NOT EXISTS "` + schema + `"`
	if first {
		stmt = `DROP SCHEMA IF EXISTS "` + schema + `" CASCADE; CREATE SCHEMA "` + schema + `"`
	}
	if _, err := admin.Exec(ctx, stmt); err != nil {
		return "", err
	}

	u, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	// libpq `options` runtime parameter: sets search_path on every connection the
	// pool opens (verified: `SHOW search_path` reflects it, unqualified DDL lands
	// in this schema). url.Values encodes the space and '=' safely.
	q := u.Query()
	q.Set("options", "-c search_path="+schema)
	u.RawQuery = q.Encode()
	return u.String(), nil
}
