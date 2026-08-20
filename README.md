# pmapa/svckit

The shared service toolkit for PMapa backend services — the boilerplate every
stateless Connect-RPC domain service used to repeat, extracted so a new service
is only **proto + store + handlers**. It is a *library*, not a service. Consumed
by `auth`, `user`, `travel`, `message`, `notification`, `stats`, … via a local
`replace` (`../svckit`) in each `go.mod`, and is part of `go.work`.

`svckit` stays **domain-free**: nothing here knows about profiles, trips or any
proto package (the exceptions are `notify`/`metrics`, thin cross-service clients
for the notification/stats protos). Additions must be boilerplate shared by ≥2
services — resist growing this into a framework.

## Packages / files

| File / package | Provides |
|----------------|----------|
| `svckit.go` | Package doc. |
| `server.go` | `Serve(name, addr, register, opts…)` + `Option`s `WithReadyCheck` / `WithStats`. The standard h2c HTTP server, health + internal ops endpoints, graceful shutdown, structured-log wiring. |
| `caller.go` | `CallerID[T](req)` — gateway identity (`X-User-Id`, validated as a canonical UUID). `InternalErr(err)`, `InvalidArg(msg)` — Connect error helpers. |
| `config.go` | `Config{HTTPAddr, DatabaseURL}`, `ConfigFromEnv(prefix)`, `Getenv(k, def)`. |
| `logging.go` | Internal: `logRing` (bounded WARN+ ring buffer behind a slog JSON writer) + `multiHandler` (level-gated fan-out). Powers `/internal/logz`. |
| `middleware.go` | Internal cross-cutting HTTP layers (recover → request-id → access log) + `RequestID(ctx)`. Applied by `Serve`. |
| `pg/migrate.go` | `Migrate(ctx, pool, lockKey, fsys, dir)` — advisory-locked embedded-SQL migration runner. |
| `pg/pool.go` | `NewPool(ctx, url)` — configured `*pgxpool.Pool` with raised connection-count floors. |
| `pg/query.go` | `Args` (positional `$n` builder), `Pager{Default,Max}.Clamp`, `EncodeCursor` / `DecodeCursor` (opaque keyset cursors). |
| `pgtest/pgtest.go` | `SchemaURL(ctx, baseURL, schema)` — per-package Postgres schema isolation for tests. |
| `metrics/metrics.go` | `Pusher` (`New`, `Inc`, `Reconcile`) — self-healing metrics client for the stats service. |
| `notify/notify.go` | `Client` (`New`, `Notify`) — fire-and-forget client for the notification service. |

## Server bootstrap

`Serve(name, addr string, register func(mux *http.ServeMux), opts ...Option) error`
is the whole runtime a service needs:

- **Handler mount** — the `register` callback receives a fresh `*http.ServeMux`
  on which it mounts its generated Connect handler(s), e.g.
  `mux.Handle(userv1connect.NewUserServiceHandler(svc))`.
- **Protocols** — HTTP/1.1 + unencrypted HTTP/2 (h2c prior-knowledge); TLS is
  terminated at the nginx edge. Long-lived streams (e.g. `message.Subscribe`)
  are supported: no Read/Write timeout, only `ReadHeaderTimeout` (10s),
  `IdleTimeout` (60s), `MaxHeaderBytes` (1 MiB).
- **Logging** — sets the default `slog` logger (tagged `service=<name>`) to a
  `multiHandler` fanning JSON to stderr (INFO+) and to an in-memory WARN+ ring.
  `slog.SetDefault` also reroutes the stdlib `log` package, so `log.Printf`
  becomes structured JSON.
- **Middleware** — every request passes through recover (panic → logged 500,
  process survives) → request-id (echo/mint `X-Request-Id`, carried in ctx) →
  access log (one structured line: method, path, status, `dur_ms`, `request_id`).
- **Graceful shutdown** — `ListenAndServe` runs in a goroutine reporting through
  an error channel (so a bind failure still lets the caller's deferred cleanup,
  e.g. `pool.Close`, run); SIGINT/SIGTERM triggers `srv.Shutdown` with a 10s
  deadline.

Options:

- `WithReadyCheck(fn func(ctx) error)` — wires `/readyz` to a real probe
  (typically a DB ping), bounded by a 3s timeout. Absent ⇒ `/readyz` is a
  constant 200.
- `WithStats(fn func(ctx) (map[string]int64, error))` — supplies the domain
  counts served at `/internal/stats`. Absent ⇒ empty object.

## Identity

Domain services never verify tokens. The nginx gateway authenticates the request,
strips any client-supplied `X-User-Id`, then injects the trusted caller id for
domain routes. Handlers read it with:

```go
func CallerID[T any](req *connect.Request[T]) (string, error)
```

It returns the `X-User-Id` header, or `CodeUnauthenticated` when the header is
missing **or not a canonical 8-4-4-4-12 hex UUID**. The UUID check is intentional:
every `user_id`/`author_id` column is `uuid`, so a malformed/forged header would
otherwise reach the database as a driver error rather than a clean auth failure.
The check is dependency-free (`isCanonicalUUID`) to keep svckit lean.

This underpins the **self-scoped RPC pattern**: a handler calls `CallerID(req)`
and scopes every query to that id, so requests can only ever touch the caller's
own rows — even under the gateway's generic domain route. Storage/infra failures
go through `InternalErr(err)` (logs the real error server-side, returns a generic
`CodeInternal` so SQL/host detail never crosses the RPC boundary); bad input uses
`InvalidArg(msg)`.

## Postgres helpers (`svckit/pg`)

- **`Args`** — `a.Next(v)` appends `v` to `a.Vals` and returns its placeholder
  (`"$1"`, `"$2"`, …), keeping indices correct when parts of a query are optional.
- **`Pager{Default, Max}`** — `Clamp(limit)` bounds a client-supplied page size:
  `≤0` ⇒ `Default`, `>Max` ⇒ `Max`, else `limit`.
- **Keyset cursors** — `EncodeCursor(t time.Time, id string) string` packs a
  `(row time, tie-break id)` keyset into an opaque `base64url("<unixNano>|<id>")`
  token; `DecodeCursor(s) (t, id, ok)` unpacks it, returning `ok=false` for an
  empty or malformed token, which callers treat as "first page".
- **`Migrate(ctx, pool, lockKey, fsys, dir)`** — one-off-on-boot runner. Takes a
  `pg_advisory_lock(lockKey)` (each service passes its own unique key) so
  concurrent replicas don't race, ensures `schema_migrations(version, applied_at)`,
  then applies every not-yet-recorded `*.sql` under `dir` of the embedded `fsys`
  in lexical order, recording each version.
- **`NewPool(ctx, url)`** — opens a `*pgxpool.Pool` from the URL and `Ping`s it
  (closing on failure). Keeps pgx's defaults but **raises floors**: `MaxConns` to
  at least 10, `MinConns` to at least 2 (pgx defaults are `max(4, NumCPU)` / `0`,
  thin for a service serving unary RPCs alongside a streaming listener), and sets
  `MaxConnLifetimeJitter` to 5m so a pool doesn't reconnect in lockstep. Floors
  only, so a deploy can still request a larger pool via URL params
  (`pool_max_conns`, `pool_min_conns`, …).

## Health / ops endpoints

`Serve` mounts four endpoints beside the service's Connect routes:

- **`/healthz`** — liveness. Constant 200; the process is up.
- **`/readyz`** — readiness. 200 when the `WithReadyCheck` probe passes (or none
  is set), 503 (logged) when it fails, so an orchestrator holds traffic off a pod
  that can't reach its DB.
- **`/internal/logz`** — no gateway route; the ops bot (telegrambot) polls it with
  `?since=<seq>` and gets back the WARN+ JSON log records newer than that cursor
  from the ring (bounded, so a long-gone error isn't re-sent).
- **`/internal/stats`** — no gateway route; the ops bot pulls this service's domain
  counts (from the `WithStats` source) as JSON to aggregate into its periodic
  report. Empty object when no source is registered.

## Config

`ConfigFromEnv(envPrefix string) (Config, error)` loads the common config every
stateless service shares:

- `<PREFIX>_HTTP_ADDR` (e.g. `USER_HTTP_ADDR`) — listen address, default `:8080`.
- `DATABASE_URL` — shared by convention, **required** (error if empty).

`Getenv(k, def)` is the value-or-default helper behind it.

## How services use it

```go
func run(ctx context.Context) error {
	cfg, err := svckit.ConfigFromEnv("USER") // USER_HTTP_ADDR + DATABASE_URL
	if err != nil {
		return err
	}

	pool, err := pg.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := pg.Migrate(ctx, pool, userLockKey, migrationsFS, "migrations"); err != nil {
		return err
	}

	svc := service.New(pool) // handlers call svckit.CallerID(req) and self-scope
	return svckit.Serve("user", cfg.HTTPAddr,
		func(mux *http.ServeMux) {
			mux.Handle(userv1connect.NewUserServiceHandler(svc))
		},
		svckit.WithReadyCheck(func(ctx context.Context) error { return pool.Ping(ctx) }),
		svckit.WithStats(svc.Counts),
	)
}
```

Each service `Dockerfile` copies svckit into the build context
(`COPY svckit ./svckit` — builds run from the repo root).
