package pg

import (
	"testing"
	"time"
)

func TestArgsPlaceholders(t *testing.T) {
	var a Args
	if p := a.Next("x"); p != "$1" {
		t.Errorf("first placeholder = %q", p)
	}
	if p := a.Next(42); p != "$2" {
		t.Errorf("second placeholder = %q", p)
	}
	if len(a.Vals) != 2 || a.Vals[0] != "x" || a.Vals[1] != 42 {
		t.Errorf("vals = %+v", a.Vals)
	}
}

func TestPagerClamp(t *testing.T) {
	p := Pager{Default: 20, Max: 100}
	cases := map[int]int{0: 20, -5: 20, 10: 10, 100: 100, 999: 100}
	for in, want := range cases {
		if got := p.Clamp(in); got != want {
			t.Errorf("Clamp(%d)=%d want %d", in, got, want)
		}
	}
}

func TestCursorRoundTrip(t *testing.T) {
	when := time.Unix(0, 1_700_000_000_123_456_789)
	enc := EncodeCursor(when, "row-42")
	got, id, ok := DecodeCursor(enc)
	if !ok || !got.Equal(when) || id != "row-42" {
		t.Fatalf("round trip: t=%v id=%q ok=%v", got, id, ok)
	}
}

func TestDecodeCursorRejectsGarbage(t *testing.T) {
	for _, s := range []string{"", "!!!not-base64!!!", "bm8tcGlwZQ"} {
		if _, _, ok := DecodeCursor(s); ok {
			t.Errorf("DecodeCursor(%q) should not decode", s)
		}
	}
}
