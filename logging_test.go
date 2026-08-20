package svckit

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestLogRingCapturesWarnAndAbove(t *testing.T) {
	ring := newLogRing(10)
	logger := slog.New(multiHandler{
		slog.NewJSONHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelInfo}),
		slog.NewJSONHandler(ring, &slog.HandlerOptions{Level: slog.LevelWarn}),
	})

	logger.Info("hello info") // must NOT reach the WARN+ ring
	logger.Warn("careful")
	logger.Error("boom")

	lines := ring.since(0)
	if len(lines) != 2 {
		t.Fatalf("ring has %d lines, want 2 (warn+error)", len(lines))
	}
	joined := lines[0].Line + lines[1].Line
	if strings.Contains(joined, "hello info") {
		t.Fatal("INFO leaked into the WARN+ ring")
	}
	if !strings.Contains(joined, "careful") || !strings.Contains(joined, "boom") {
		t.Fatalf("missing warn/error content: %q", joined)
	}

	// Cursor: since(first.Seq) returns only the records after it.
	newer := ring.since(lines[0].Seq)
	if len(newer) != 1 || newer[0].Seq != lines[1].Seq {
		t.Fatalf("incremental since broken: %+v", newer)
	}
}

func TestLogRingEvictsOldest(t *testing.T) {
	ring := newLogRing(3)
	for i := 0; i < 5; i++ {
		_, _ = ring.Write([]byte(fmt.Sprintf("line%d\n", i)))
	}
	lines := ring.since(0)
	if len(lines) != 3 {
		t.Fatalf("ring kept %d, want 3", len(lines))
	}
	// line0/line1 (seq 1,2) evicted; oldest kept is line2 (seq 3).
	if !strings.Contains(lines[0].Line, "line2") || lines[0].Seq != 3 || lines[2].Seq != 5 {
		t.Fatalf("unexpected window: %+v", lines)
	}
}
