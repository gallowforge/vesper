package redact

import (
	"strings"
	"testing"
)

// A line of exactly n characters is whole; one more and it is cut to n, the
// last of them an ellipsis.
func TestLineCutsAtN(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"abcde", 5, "abcde"},
		{"abcdef", 5, "abcd…"},
		{"abcd", 5, "abcd"},
		{"", 5, ""},
		{"çàéîõü", 5, "çàéî…"},
		{"çàéîõ", 5, "çàéîõ"},
	}
	for _, c := range cases {
		if got := Line(c.in, c.n); got != c.want {
			t.Errorf("Line(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
	// The cut is made after the secrets are taken out, so no half of one is left.
	got := Line("see https://example.test/"+strings.Repeat("a", 50)+" and more", 30)
	if got != "see https://example.test/… an…" || len([]rune(got)) != 30 {
		t.Errorf("got %q (%d characters)", got, len([]rune(got)))
	}
}
