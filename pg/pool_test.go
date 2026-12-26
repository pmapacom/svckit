package pg

import (
	"context"
	"net/url"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pmapacom/svckit/pgtest"
)

// Default points at the local compose Postgres; override with TEST_DATABASE_URL.
const defaultTestDB = "postgres://postgres:devpass@localhost:55432/pmapa_test?sslmode=disable"

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// testURL hands back a connection URL scoped to this package's own schema, so
// migrations land in an isolated namespace instead of the shared database.
func testURL(t *testing.T) string {
	t.Helper()
	base := envOr("TEST_DATABASE_URL", defaultTestDB)
	// Schema name must not start with "pg_" — that prefix is reserved for
	// Postgres system catalogs and is rejected (SQLSTATE 42939).
	u, err := pgtest.SchemaURL(context.Background(), base, "svckit_pg")
	if err != nil {
		t.Skipf("no test database (%v)", err)
	}
	return u
}

// --- NewPool ---

func TestNewPoolInvalidURL(t *testing.T) {
	if _, err := NewPool(context.Background(), "://not a dsn"); err == nil {
		t.Fatal("expected error for invalid DATABASE_URL")
	}
}

func TestNewPoolUnreachable(t *testing.T) {
	// Well-formed DSN, nothing listening: ParseConfig succeeds but Ping fails,
	// so NewPool must close the pool and surface the error.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := NewPool(ctx, "postgres://u:p@127.0.0.1:1/db?sslmode=disable"); err == nil {
		t.Fatal("expected error connecting to an unreachable server")
	}
}

func TestNewPoolRaisesFloors(t *testing.T) {
	pool, err := NewPool(context.Background(), testURL(t))
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}
	defer pool.Close()

	cfg := pool.Config()
	if cfg.MaxConns < 10 {
		t.Errorf("MaxConns = %d, want >= 10 (floor raised)", cfg.MaxConns)
	}
	if cfg.MinConns < 2 {
		t.Errorf("MinConns = %d, want >= 2 (floor raised)", cfg.MinConns)
	}
	if cfg.MaxConnLifetimeJitter == 0 {
		t.Error("MaxConnLifetimeJitter = 0, want a staggering jitter")
	}
	if err := pool.Ping(context.Background()); err != nil {
		t.Errorf("ping a live pool: %v", err)
	}
}

func TestNewPoolRespectsLargerPool(t *testing.T) {
	// A deploy can still size the pool UP via the URL; NewPool only raises floors.
	u, err := url.Parse(testURL(t))
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	q := u.Query()
	q.Set("pool_max_conns", "20")
	u.RawQuery = q.Encode()

	pool, err := NewPool(context.Background(), u.String())
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}
	defer pool.Close()
	if cfg := pool.Config(); cfg.MaxConns != 20 {
		t.Errorf("MaxConns = %d, want 20 (URL override kept)", cfg.MaxConns)
	}
}

// --- Migrate ---

func TestMigrate(t *testing.T) {
	ctx := context.Background()
	pool, err := NewPool(ctx, testURL(t))
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}
	defer pool.Close()

	// A previous run may have left these behind in the shared schema.
	if _, err := pool.Exec(ctx,
		`DROP TABLE IF EXISTS migrate_widgets; DROP TABLE IF EXISTS schema_migrations;`); err != nil {
		t.Fatalf("pre-clean: %v", err)
	}

	fsys := fstest.MapFS{
		"migrations/0001_widgets.sql": {Data: []byte(
			`CREATE TABLE migrate_widgets (id text PRIMARY KEY, name text NOT NULL);`)},
		"migrations/0002_seed.sql": {Data: []byte(
			`INSERT INTO migrate_widgets (id, name) VALUES ('w1', 'first');`)},
		// A non-.sql entry must be ignored by the runner.
		"migrations/README.md": {Data: []byte("not a migration")},
	}
	const lockKey = 918273645

	if err := Migrate(ctx, pool, lockKey, fsys, "migrations"); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// The seed row proves both files ran, in lexical order.
	var name string
	if err := pool.QueryRow(ctx, `SELECT name FROM migrate_widgets WHERE id = 'w1'`).Scan(&name); err != nil {
		t.Fatalf("read seeded row: %v", err)
	}
	if name != "first" {
		t.Errorf("seeded name = %q, want \"first\"", name)
	}

	// Both versions recorded; README.md skipped.
	var applied int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&applied); err != nil {
		t.Fatalf("count migrations: %v", err)
	}
	if applied != 2 {
		t.Errorf("schema_migrations rows = %d, want 2", applied)
	}

	// Idempotent: a second run applies nothing. If 0002 replayed, the seed
	// INSERT would violate the primary key and Migrate would error.
	if err := Migrate(ctx, pool, lockKey, fsys, "migrations"); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM migrate_widgets`).Scan(&rows); err != nil {
		t.Fatalf("count widgets: %v", err)
	}
	if rows != 1 {
		t.Errorf("widget rows after re-run = %d, want 1 (migrations not replayed)", rows)
	}
}

func TestMigrateMissingDir(t *testing.T) {
	ctx := context.Background()
	pool, err := NewPool(ctx, testURL(t))
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}
	defer pool.Close()

	if err := Migrate(ctx, pool, 918273646, fstest.MapFS{}, "nope"); err == nil {
		t.Fatal("expected error reading a missing migrations dir")
	}
}

func TestMigrateBadSQL(t *testing.T) {
	ctx := context.Background()
	pool, err := NewPool(ctx, testURL(t))
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}
	defer pool.Close()

	fsys := fstest.MapFS{
		"m/0001_bad.sql": {Data: []byte(`THIS IS NOT VALID SQL;`)},
	}
	if err := Migrate(ctx, pool, 918273647, fsys, "m"); err == nil {
		t.Fatal("expected error from an invalid migration statement")
	}
}

func TestMigrateRollsBackSchemaAndVersions(t *testing.T) {
	ctx := context.Background()
	pool, err := NewPool(ctx, testURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := Migrate(ctx, pool, 918273648, fstest.MapFS{"empty/README.md": {Data: []byte("empty")}}, "empty"); err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{
		"atomic/atomic_01.sql": {Data: []byte(`CREATE TABLE atomic_migration_test (id int);`)},
		"atomic/atomic_02.sql": {Data: []byte(`INVALID SQL;`)},
	}
	if err := Migrate(ctx, pool, 918273648, fsys, "atomic"); err == nil {
		t.Fatal("expected migration failure")
	}
	var table *string
	if err := pool.QueryRow(ctx, `SELECT to_regclass('atomic_migration_test')::text`).Scan(&table); err != nil {
		t.Fatal(err)
	}
	if table != nil {
		t.Fatalf("failed migration left table %s", *table)
	}
	var versions int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE version LIKE 'atomic_%'`).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if versions != 0 {
		t.Fatalf("failed migration recorded %d versions", versions)
	}
}

func TestMigrateCancelledLockDoesNotBlockNextRun(t *testing.T) {
	ctx := context.Background()
	pool, err := NewPool(ctx, testURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	lock, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	const key = 918273649
	if _, err := lock.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, key); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	fsys := fstest.MapFS{"empty/README.md": {Data: []byte("empty")}}
	if err := Migrate(short, pool, key, fsys, "empty"); err == nil {
		t.Fatal("expected cancellation")
	}
	if err := lock.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	next, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	if err := Migrate(next, pool, key, fsys, "empty"); err != nil {
		t.Fatalf("migration after cancellation: %v", err)
	}
}
