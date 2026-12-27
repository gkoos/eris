package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stagedConfigFile writes a configuration with two folder sources and returns the config
// path, the index path and the first folder.
func stagedConfigFile(t *testing.T) (configPath string, dbPath string, first string) {
	t.Helper()

	first = t.TempDir()
	second := t.TempDir()
	if err := os.WriteFile(filepath.Join(first, "a.md"), []byte("# A\n\nalpha original words"), 0o644); err != nil {
		t.Fatalf("write a: %v", err)
	}
	if err := os.WriteFile(filepath.Join(second, "b.md"), []byte("# B\n\nbravo original words"), 0o644); err != nil {
		t.Fatalf("write b: %v", err)
	}
	dbPath = filepath.Join(t.TempDir(), "index.db")
	content := "db:\n  path: '" + filepath.ToSlash(dbPath) + "'\nembedding:\n  provider: \"bow-local\"\nsources:\n" +
		"  - id: \"a\"\n    type: \"folder\"\n    path: '" + filepath.ToSlash(first) + "'\n" +
		"  - id: \"b\"\n    type: \"folder\"\n    path: '" + filepath.ToSlash(second) + "'\n"

	return writeConfigFile(t, content), dbPath, first
}

// runJSON runs one command that must exit zero and decodes the JSON it printed.
func runJSON(t *testing.T, app *App, args ...string) map[string]any {
	t.Helper()

	out := captureStdout(t, func() {
		if exit := app.Run(args); exit != exitCodeOK {
			t.Fatalf("eris %v exit code: %d", args, exit)
		}
	})
	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}

	return payload
}

// queryDocumentIDs runs a lexical query and returns the document ids it found.
func queryDocumentIDs(t *testing.T, app *App, dbPath string, text string) []string {
	t.Helper()

	out := captureStdout(t, func() {
		if exit := app.Run([]string{"query", "--q", text, "--db", dbPath, "--mode", "lexical", "--json"}); exit != exitCodeOK {
			t.Fatalf("query %q exit code: %d", text, exit)
		}
	})
	var payload struct {
		Results []struct {
			DocumentID string `json:"documentId"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("query stdout is not JSON: %v\n%s", err, out)
	}
	ids := make([]string, 0, len(payload.Results))
	for _, result := range payload.Results {
		ids = append(ids, result.DocumentID)
	}

	return ids
}

func TestStagedRebuildFromTheCommandLine(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	configPath, dbPath, first := stagedConfigFile(t)
	app := newTestApp(t)

	// Build the live index from the configuration.
	runJSON(t, app, "index", "--config", configPath, "--json")
	if err := os.WriteFile(filepath.Join(first, "a.md"), []byte("# A\n\nalpha changed words"), 0o644); err != nil {
		t.Fatalf("change a: %v", err)
	}

	init := runJSON(t, app, "index", "--config", configPath, "--rebuild-init", "--json")
	if init["command"] != "rebuild-init" || init["replaced"] != false || init["dbPath"] != dbPath {
		t.Fatalf("init payload = %v", init)
	}
	stagedPath := dbPath + ".rebuild"
	if _, err := os.Stat(stagedPath); err != nil {
		t.Fatalf("the replacement was not created: %v", err)
	}

	// One source is filled into the replacement with its own attempt id.
	fill := runJSON(t, app, "index", "--config", configPath, "--only", "a", "--staged", "--attempt-id", "attempt-a", "--json")
	if fill["staged"] != true || fill["scoped"] != true {
		t.Fatalf("staged payload = %v, want staged and scoped", fill)
	}
	sources, _ := fill["sources"].([]any)
	if len(sources) != 1 {
		t.Fatalf("staged sources = %v, want one", fill["sources"])
	}
	entry, _ := sources[0].(map[string]any)
	if entry["id"] != "a" || entry["attemptId"] != "attempt-a" || entry["outcome"] != "success" {
		t.Fatalf("staged source = %v, want the committed attempt", entry)
	}

	// The live index still answers with the earlier text while the rebuild is staged.
	if ids := queryDocumentIDs(t, app, dbPath, "changed"); len(ids) != 0 {
		t.Fatalf("the live index must not hold the staged text yet: %v", ids)
	}

	// An ordinary run is refused while the rebuild is staged.
	var exit int
	stderr := captureStderr(t, func() {
		exit = app.Run([]string{"index", "--config", configPath, "--only", "a", "--json"})
	})
	if exit != exitCodeInvalidUsage || !strings.Contains(stderr, "staged") {
		t.Fatalf("ordinary run exit = %d, stderr = %q, want a staged refusal", exit, stderr)
	}

	runJSON(t, app, "index", "--config", configPath, "--only", "b", "--staged", "--attempt-id", "attempt-b", "--json")
	published := runJSON(t, app, "index", "--config", configPath, "--rebuild-publish", "--json")
	if published["command"] != "rebuild-publish" || published["dbPath"] != dbPath {
		t.Fatalf("publish payload = %v", published)
	}
	names, _ := published["sources"].([]any)
	if len(names) != 2 || names[0] != "a" || names[1] != "b" {
		t.Fatalf("published sources = %v, want [a b]", published["sources"])
	}
	if _, err := os.Stat(stagedPath); !os.IsNotExist(err) {
		t.Fatalf("the replacement must be gone after publishing, got %v", err)
	}

	if ids := queryDocumentIDs(t, app, dbPath, "changed"); len(ids) != 1 || ids[0] != "a/a.md" {
		t.Fatalf("the published index must hold the new text, got %v", ids)
	}
	state := runJSON(t, app, "stats", "--config", configPath, "--source", "a", "--json")
	sourceState, _ := state["source"].(map[string]any)
	if sourceState["attemptId"] != "attempt-a" {
		t.Fatalf("source state = %v, want the staged attempt", sourceState)
	}
}

func TestStagedRebuildRefusesInvalidFlagCombinations(t *testing.T) {
	app := newTestApp(t)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"rebuild and init", []string{"--rebuild", "--rebuild-init", "--db", "x.db"}, "cannot be combined"},
		{"init and publish", []string{"--rebuild-init", "--rebuild-publish", "--db", "x.db"}, "cannot be combined"},
		{"rebuild and staged", []string{"--rebuild", "--staged", "--only", "a", "--db", "x.db"}, "cannot be combined"},
		{"init with a folder", []string{"--rebuild-init", "some-folder", "--db", "x.db"}, "take only --db or db.path"},
		{"discard with only", []string{"--rebuild-discard", "--only", "a", "--db", "x.db"}, "take only --db or db.path"},
		{"staged without only", []string{"--staged", "--db", "x.db"}, "needs at least one --only"},
		{"staged with a source flag", []string{"--staged", "--only", "a", "--source", "b=x", "--db", "x.db"}, "--staged"},
		{"staged with scoped", []string{"--staged", "--only", "a", "--scoped", "--db", "x.db"}, "--staged"},
		{"publish with only", []string{"--rebuild-publish", "--only", "a", "--db", "x.db"}, "--rebuild-publish"},
		{"publish with a folder", []string{"--rebuild-publish", "some-folder", "--db", "x.db"}, "--rebuild-publish"},
		{"init without a db", []string{"--rebuild-init"}, "needs --db or db.path"},
		{"discard without a db", []string{"--rebuild-discard"}, "needs --db or db.path"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var exit int
			stderr := captureStderr(t, func() { exit = app.Run(append([]string{"index"}, tc.args...)) })
			if exit != exitCodeInvalidUsage || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit = %d, stderr = %q, want a refusal mentioning %q", exit, stderr, tc.want)
			}
		})
	}
}

func TestStagedRebuildStepsNeedAReplacementAndSources(t *testing.T) {
	configPath, dbPath, _ := stagedConfigFile(t)
	app := newTestApp(t)

	// Filling or publishing without an initialised replacement names the command to run.
	var exit int
	stderr := captureStderr(t, func() {
		exit = app.Run([]string{"index", "--config", configPath, "--only", "a", "--staged", "--json"})
	})
	if exit != exitCodeInvalidUsage || !strings.Contains(stderr, "rebuild-init") {
		t.Fatalf("staged without a replacement: exit = %d, stderr = %q, want the rebuild-init guidance", exit, stderr)
	}
	stderr = captureStderr(t, func() {
		exit = app.Run([]string{"index", "--config", configPath, "--rebuild-publish", "--json"})
	})
	if exit != exitCodeInvalidUsage || !strings.Contains(stderr, "rebuild-init") {
		t.Fatalf("publish without a replacement: exit = %d, stderr = %q, want the rebuild-init guidance", exit, stderr)
	}

	// Publishing a replacement that is missing a source is refused and creates no live index.
	runJSON(t, app, "index", "--config", configPath, "--rebuild-init", "--json")
	runJSON(t, app, "index", "--config", configPath, "--only", "a", "--staged", "--json")
	stderr = captureStderr(t, func() {
		exit = app.Run([]string{"index", "--config", configPath, "--rebuild-publish", "--json"})
	})
	if exit != exitCodeInvalidUsage || !strings.Contains(stderr, "incomplete") || !strings.Contains(stderr, "b") {
		t.Fatalf("incomplete publish: exit = %d, stderr = %q, want the missing source named", exit, stderr)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("a refused publish must not create the live index: %v", err)
	}
}

func TestStagedRebuildDiscardFromTheCommandLine(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	configPath, dbPath, _ := stagedConfigFile(t)
	app := newTestApp(t)

	runJSON(t, app, "index", "--config", configPath, "--json")
	runJSON(t, app, "index", "--config", configPath, "--rebuild-init", "--json")

	discard := runJSON(t, app, "index", "--config", configPath, "--rebuild-discard", "--json")
	if discard["command"] != "rebuild-discard" || discard["discarded"] != true {
		t.Fatalf("discard payload = %v", discard)
	}
	if _, err := os.Stat(dbPath + ".rebuild"); !os.IsNotExist(err) {
		t.Fatalf("the replacement must be gone, got %v", err)
	}
	again := runJSON(t, app, "index", "--config", configPath, "--rebuild-discard", "--json")
	if again["discarded"] != false {
		t.Fatalf("second discard payload = %v, want nothing discarded", again)
	}
	// An ordinary refresh works again once the replacement is gone.
	runJSON(t, app, "index", "--config", configPath, "--only", "a", "--json")

	// A second init over an existing replacement reports that it cleared it.
	runJSON(t, app, "index", "--config", configPath, "--rebuild-init", "--json")
	second := runJSON(t, app, "index", "--config", configPath, "--rebuild-init", "--json")
	if second["replaced"] != true {
		t.Fatalf("second init payload = %v, want the earlier replacement reported", second)
	}
}

func TestStagedRebuildFillsEachSourceWithItsOwnCredentials(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("GITHUB_TOKEN", "github-secret-token")
	api := githubStubAPI(t)
	t.Setenv("ERIS_GITHUB_API_URL", api.URL)
	t.Setenv("CONFLUENCE_USERNAME", "user")
	t.Setenv("CONFLUENCE_TOKEN", "confluence-secret-token")
	t.Setenv("CONFLUENCE_AUTH_MODE", "classic")
	site := confluenceStubSite(t)
	seed := site.URL + "/wiki/spaces/DOCS/pages/1001/Page"

	dbPath := filepath.Join(t.TempDir(), "index.db")
	configPath := writeConfigFile(t, "db:\n  path: '"+filepath.ToSlash(dbPath)+"'\nembedding:\n  provider: \"bow-local\"\nsources:\n"+
		"  - id: \"gh\"\n    type: \"github\"\n    repository: \"acme/docs\"\n    branch: \"main\"\n"+
		"  - id: \"corp\"\n    type: \"confluence\"\n    seeds:\n      - \""+seed+"\"\n")
	app := newTestApp(t)

	runJSON(t, app, "index", "--config", configPath, "--rebuild-init", "--json")

	// Each source is filled with only its own credentials in the environment.
	t.Setenv("CONFLUENCE_USERNAME", "")
	t.Setenv("CONFLUENCE_TOKEN", "")
	t.Setenv("CONFLUENCE_AUTH_MODE", "")
	runJSON(t, app, "index", "--config", configPath, "--only", "gh", "--staged", "--attempt-id", "attempt-gh", "--json")

	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("ERIS_GITHUB_API_URL", "")
	t.Setenv("CONFLUENCE_USERNAME", "user")
	t.Setenv("CONFLUENCE_TOKEN", "confluence-secret-token")
	t.Setenv("CONFLUENCE_AUTH_MODE", "classic")
	runJSON(t, app, "index", "--config", configPath, "--only", "corp", "--staged", "--attempt-id", "attempt-corp", "--json")

	// Publishing needs no origin and no credentials.
	t.Setenv("CONFLUENCE_USERNAME", "")
	t.Setenv("CONFLUENCE_TOKEN", "")
	t.Setenv("CONFLUENCE_AUTH_MODE", "")
	published := runJSON(t, app, "index", "--config", configPath, "--rebuild-publish", "--json")
	if published["command"] != "rebuild-publish" {
		t.Fatalf("publish payload = %v", published)
	}

	if ids := queryDocumentIDs(t, app, dbPath, "apricot"); len(ids) == 0 || !strings.Contains(strings.Join(ids, " "), "gh/docs/a.md") {
		t.Fatalf("github results = %v, want gh/docs/a.md", ids)
	}
	if ids := queryDocumentIDs(t, app, dbPath, "stub"); len(ids) == 0 || !strings.Contains(strings.Join(ids, " "), "corp/") {
		t.Fatalf("confluence results = %v, want the crawled page", ids)
	}
}

func TestRemoveSourceRefusesStagedRebuildFlags(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	configPath, dbPath, _ := stagedConfigFile(t)
	app := newTestApp(t)
	runJSON(t, app, "index", "--config", configPath, "--json")

	cases := []struct {
		name string
		args []string
	}{
		{"init", []string{"--rebuild-init"}},
		{"publish", []string{"--rebuild-publish"}},
		{"discard", []string{"--rebuild-discard"}},
		{"staged", []string{"--staged", "--only", "a"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"index", "--config", configPath, "--remove-source", "a"}, tc.args...)
			var exit int
			stderr := captureStderr(t, func() { exit = app.Run(args) })
			if exit != exitCodeInvalidUsage || !strings.Contains(stderr, "--remove-source") {
				t.Fatalf("exit = %d, stderr = %q, want a --remove-source refusal", exit, stderr)
			}
		})
	}

	// Neither the documents nor the index were touched by the refused commands.
	if ids := queryDocumentIDs(t, app, dbPath, "alpha"); len(ids) != 1 || ids[0] != "a/a.md" {
		t.Fatalf("documents after refused removals = %v, want the indexed source intact", ids)
	}
	if _, err := os.Stat(dbPath + ".rebuild"); !os.IsNotExist(err) {
		t.Fatalf("a refused --rebuild-init must not create a replacement, got %v", err)
	}
}
