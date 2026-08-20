package pg

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Args builds a parameterized query, handing out $1,$2,… as values are added.
// It keeps placeholder indices correct when parts of a query are optional.
type Args struct{ Vals []any }

// Next registers v and returns its placeholder ("$1", "$2", …).
func (a *Args) Next(v any) string {
	a.Vals = append(a.Vals, v)
	return "$" + strconv.Itoa(len(a.Vals))
}

// Pager clamps client-supplied page limits into [1, Max] with a default.
type Pager struct{ Default, Max int }

// Clamp returns limit bounded by the pager's Default/Max.
func (p Pager) Clamp(limit int) int {
	if limit <= 0 {
		return p.Default
	}
	if limit > p.Max {
		return p.Max
	}
	return limit
}

// EncodeCursor packs a keyset (row time + tie-break id) into an opaque token.
func EncodeCursor(t time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d|%s", t.UnixNano(), id)))
}

// DecodeCursor unpacks a token produced by EncodeCursor. ok is false for an
// empty or malformed token — callers treat that as "first page".
func DecodeCursor(s string) (t time.Time, id string, ok bool) {
	if s == "" {
		return time.Time{}, "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return time.Time{}, "", false
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return time.Time{}, "", false
	}
	ns, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return time.Time{}, "", false
	}
	return time.Unix(0, ns), parts[1], true
}
