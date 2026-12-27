package db

import "testing"

func TestIndexedRevisionPrefersBlobThenVersionThenModifiedAt(t *testing.T) {
	cases := []struct {
		blob     string
		version  int
		modified string
		want     string
	}{
		{"b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0", 7, "2026-01-01T00:00:00Z", "b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0"},
		{"", 7, "2026-01-01T00:00:00Z", "7"},
		{"", 0, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"},
		{"", 0, "", ""},
		{" ", 0, " 2026-02-01T00:00:00Z ", "2026-02-01T00:00:00Z"},
	}
	for _, c := range cases {
		if got := IndexedRevision(c.blob, c.version, c.modified); got != c.want {
			t.Errorf("IndexedRevision(%q, %d, %q) = %q, want %q", c.blob, c.version, c.modified, got, c.want)
		}
	}
}
