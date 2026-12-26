package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestScopedIndexKeepsOtherSourcesFromTheCommandLine(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")

	first := t.TempDir()
	second := t.TempDir()
	copyFixtureCorpus(t, filepath.Join("testdata", "e2e-corpus"), first)
	copyFixtureCorpus(t, filepath.Join("testdata", "e2e-corpus"), second)
	dbPath := filepath.Join(t.TempDir(), "index.db")
	app := newTestApp(t)

	_ = captureStdout(t, func() {
		if exit := app.Run([]string{"index", "--source", "one=" + first, "--source", "two=" + second, "--db", dbPath, "--json"}); exit != exitCodeOK {
			t.Fatalf("index exit code: %d", exit)
		}
	})

	var out string
	_ = captureStderr(t, func() {
		out = captureStdout(t, func() {
			if exit := app.Run([]string{"index", "--scoped", "--source", "one=" + first, "--db", dbPath, "--json"}); exit != exitCodeOK {
				t.Fatalf("scoped exit code: %d", exit)
			}
		})
	})

	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	documents, ok := payload["documents"].(map[string]any)
	if !ok {
		t.Fatalf("payload has no documents object: %+v", payload)
	}
	deleted, ok := documents["deleted"].(float64)
	if !ok {
		t.Fatalf("documents.deleted = %v, want a number", documents["deleted"])
	}
	if deleted != 0 {
		t.Fatalf("documents.deleted = %v, want 0 because source two is out of scope", deleted)
	}
	if payload["scoped"] != true {
		t.Fatalf("scoped = %v, want true", payload["scoped"])
	}
}

func TestRemoveSourceRefusesOnly(t *testing.T) {
	app := newTestApp(t)

	var exit int
	stderr := captureStderr(t, func() {
		exit = app.Run([]string{"index", "--only", "wiki", "--remove-source", "wiki", "--db", "x.db"})
	})
	if exit != exitCodeInvalidUsage || !strings.Contains(stderr, "--only") {
		t.Fatalf("exit = %d, stderr = %q, want a refusal naming --only", exit, stderr)
	}
}

func TestStatsSourceRefusesFailIfStale(t *testing.T) {
	app := newTestApp(t)

	var exit int
	stderr := captureStderr(t, func() {
		exit = app.Run([]string{"stats", "--db", "x.db", "--source", "wiki", "--fail-if-stale"})
	})
	if exit != exitCodeInvalidUsage || !strings.Contains(stderr, "--fail-if-stale") {
		t.Fatalf("exit = %d, stderr = %q, want a refusal naming --fail-if-stale", exit, stderr)
	}
}

func TestScopedIndexRefusesRebuild(t *testing.T) {
	app := newTestApp(t)

	var exit int
	stderr := captureStderr(t, func() {
		exit = app.Run([]string{"index", "--scoped", "--rebuild", "--source", "a=b", "--db", "x.db"})
	})
	if exit != exitCodeInvalidUsage {
		t.Fatalf("exit = %d, want %d (stderr: %s)", exit, exitCodeInvalidUsage, stderr)
	}
	if !strings.Contains(stderr, "--scoped") {
		t.Fatalf("stderr = %q, want a --scoped message", stderr)
	}
}
