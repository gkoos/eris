package jira

import (
	"strings"
	"time"
)

// timestampLayouts are the shapes Jira writes a timestamp in: with or without milliseconds,
// and with the offset as "+0000" or "+00:00" (or "Z").
var timestampLayouts = []string{
	"2006-01-02T15:04:05.000Z0700",
	"2006-01-02T15:04:05Z0700",
	"2006-01-02T15:04:05.000Z07:00",
	time.RFC3339,
}

// Timestamp parses a Jira timestamp and returns it in UTC RFC3339 — the representation the
// index stores, so date bounds and the recency prior compare it as they do every other
// document's date. An empty or unparseable value reports false instead of inventing a time.
func Timestamp(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	for _, layout := range timestampLayouts {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			return parsed.UTC().Format(time.RFC3339), true
		}
	}

	return "", false
}
