package query

import (
	"testing"
	"time"
)

func TestParseAge(t *testing.T) {
	cases := map[string]time.Duration{
		"":      0,
		"30d":   30 * 24 * time.Hour,
		"2w":    14 * 24 * time.Hour,
		"1 day": 24 * time.Hour,
		"12h":   12 * time.Hour,
		"90m":   90 * time.Minute,
	}

	for value, want := range cases {
		t.Run("age "+value, func(t *testing.T) {
			got, err := ParseAge(value)
			if err != nil {
				t.Fatalf("ParseAge(%q): %v", value, err)
			}
			if got != want {
				t.Fatalf("ParseAge(%q) = %v, want %v", value, got, want)
			}
		})
	}

	if _, err := ParseAge("soon"); err == nil {
		t.Fatal("expected an error for an unparsable age")
	}
}
