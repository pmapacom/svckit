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

	extOnce sync.Once
	extErr  error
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

	if err := ensureExtensions(ctx, admin); err != nil {
		return "", err
	}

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
	q.Set("options", "-c search_path="+schema+",public")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// ensureExtensions installs the project's Postgres extensions into `public`
// once per test binary, mirroring env/db/external/extensions.sql (which the
// admin runs per database in production). pg_trgm (message body search) and
// btree_gist (stay booking exclusion constraints) must sit in a schema every
// per-package schema can reach. SchemaURL isolates each package behind its own
// search_path with `public` appended as the shared fallback, so the extensions
// belong in `public`: a per-package schema is dropped (DROP SCHEMA ... CASCADE)
// at the start of each run and would otherwise take the extension with it.
// Relocating any extension a previous run left in another schema keeps the set
// stable across runs. sync.Once makes this safe under the parallel `go test`
// that drives different packages concurrently.
func ensureExtensions(ctx context.Context, admin *pgxpool.Pool) error {
	extOnce.Do(func() {
		const stmt = `
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;
CREATE EXTENSION IF NOT EXISTS btree_gist WITH SCHEMA public;
DO $$
DECLARE r record;
BEGIN
	FOR r IN
		SELECT e.extname
		FROM pg_extension e
		JOIN pg_namespace n ON n.oid = e.extnamespace
		WHERE e.extname IN ('pg_trgm', 'btree_gist')
		  AND n.nspname <> 'public'
	LOOP
		EXECUTE format('ALTER EXTENSION %I SET SCHEMA public', r.extname);
	END LOOP;
END $$;`
		_, extErr = admin.Exec(ctx, stmt)
	})
	return extErr
}
