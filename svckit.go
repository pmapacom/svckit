// Package svckit is the shared toolkit for PMapa backend services. It holds the
// boilerplate every stateless Connect-RPC service repeats — env config, the
// h2c HTTP server with /healthz and graceful shutdown, and the gateway-identity
// helpers — so a new domain service is only proto + store + handlers.
//
// Postgres helpers (advisory-locked migrations, keyset cursors, page limits)
// live in the svckit/pg subpackage.
package svckit
