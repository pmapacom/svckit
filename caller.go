package svckit

import (
	"errors"
	"log"

	"connectrpc.com/connect"
)

// CallerID reads the gateway-injected, trusted user id. Empty ⇒ unauthenticated
// (the nginx gateway only forwards domain routes after verifying the token, and
// strips any client-supplied X-User-Id, so services never re-check tokens).
//
// The id must be a canonical UUID: every user_id/author_id column is `uuid`, so
// a malformed header would otherwise reach the database and surface as a driver
// error. A non-UUID here means a broken/forged header, not a real user, so it's
// rejected as Unauthenticated rather than trusted into a query.
func CallerID[T any](req *connect.Request[T]) (string, error) {
	id := req.Header().Get("X-User-Id")
	if id == "" || !isCanonicalUUID(id) {
		return "", connect.NewError(connect.CodeUnauthenticated, errors.New("unauthenticated"))
	}
	return id, nil
}

// isCanonicalUUID reports whether s is a canonical 8-4-4-4-12 hex UUID (the form
// the gateway injects). Dependency-free on purpose — svckit stays lean and must
// not know about any proto or third-party UUID type.
func isCanonicalUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// InternalErr logs a storage/infrastructure failure server-side and returns a
// generic CodeInternal to the client. Connect ships the wrapped error's text to
// the caller, so wrapping the raw error would leak SQL, constraint names and
// host:port across the RPC boundary — the detail is logged instead of returned.
func InternalErr(err error) error {
	if err != nil {
		log.Printf("internal error: %v", err)
	}
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

// InvalidArg builds a CodeInvalidArgument error with the given message.
func InvalidArg(msg string) error {
	return connect.NewError(connect.CodeInvalidArgument, errors.New(msg))
}
