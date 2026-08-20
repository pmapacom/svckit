package svckit

import (
	"context"
	"log/slog"
	"strings"
	"sync"
)

// logRing is a bounded, concurrency-safe buffer of recent rendered log lines —
// only WARN and above, i.e. the problems worth surfacing — each tagged with a
// monotonic seq so a puller (the ops bot) fetches just what's new. It is the
// io.Writer behind a slog JSON handler.
type logRing struct {
	mu   sync.Mutex
	buf  []ringLine
	next int
	seq  int64
	full bool
}

type ringLine struct {
	Seq  int64  `json:"seq"`
	Line string `json:"line"` // the raw JSON-encoded log record
}

func newLogRing(size int) *logRing { return &logRing{buf: make([]ringLine, size)} }

// Write records each newline-delimited log line the handler emits.
func (r *logRing) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ln := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if ln == "" {
			continue
		}
		r.seq++
		r.buf[r.next] = ringLine{Seq: r.seq, Line: ln}
		r.next++
		if r.next == len(r.buf) {
			r.next, r.full = 0, true
		}
	}
	return len(p), nil
}

// since returns the buffered lines with Seq > seq, oldest first.
func (r *logRing) since(seq int64) []ringLine {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, start := r.next, 0
	if r.full {
		n, start = len(r.buf), r.next
	}
	out := make([]ringLine, 0, n)
	for i := 0; i < n; i++ {
		if l := r.buf[(start+i)%len(r.buf)]; l.Seq > seq {
			out = append(out, l)
		}
	}
	return out
}

// multiHandler fans a record out to each sub-handler enabled for its level.
// slog.Logger only consults the top handler's Enabled, so the fan-out (and the
// per-handler level gating that keeps INFO out of the WARN+ ring) lives here.
type multiHandler []slog.Handler

func (m multiHandler) Enabled(ctx context.Context, l slog.Level) bool {
	for _, h := range m {
		if h.Enabled(ctx, l) {
			return true
		}
	}
	return false
}

func (m multiHandler) Handle(ctx context.Context, r slog.Record) error {
	for _, h := range m {
		if h.Enabled(ctx, r.Level) {
			// Clone: a Record may be handed to multiple handlers.
			if err := h.Handle(ctx, r.Clone()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m multiHandler) WithAttrs(as []slog.Attr) slog.Handler {
	out := make(multiHandler, len(m))
	for i, h := range m {
		out[i] = h.WithAttrs(as)
	}
	return out
}

func (m multiHandler) WithGroup(name string) slog.Handler {
	out := make(multiHandler, len(m))
	for i, h := range m {
		out[i] = h.WithGroup(name)
	}
	return out
}
