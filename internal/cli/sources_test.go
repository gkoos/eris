package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gkoos/eris/internal/config"
	"github.com/gkoos/eris/internal/indexer"
)

func TestResolveIndexSourcesPrecedence(t *testing.T) {
	configured := []config.Source{{ID: "from-config", Path: "cfg-folder"}}

	cases := []struct {
		name    string
		folders []string
		specs   []string
		only    []string
		scoped  bool
		config  []config.Source
		wantIDs []string
		wantErr string
	}{
		{name: "nothing given indexes the working directory", wantIDs: []string{indexer.DefaultSourceID}},
		{name: "a folder argument", folders: []string{"docs"}, wantIDs: []string{indexer.DefaultSourceID}},
		{name: "source flags", specs: []string{"a=one", "b=two"}, wantIDs: []string{"a", "b"}},
		{name: "config sources", config: configured, wantIDs: []string{"from-config"}},
		{name: "a folder argument beats config", folders: []string{"docs"}, config: configured, wantIDs: []string{indexer.DefaultSourceID}},
		{name: "source flags beat config", specs: []string{"flag=one"}, config: configured, wantIDs: []string{"flag"}},
		{name: "folder and flags conflict", folders: []string{"docs"}, specs: []string{"a=one"}, wantErr: "not both"},
		{name: "malformed flag", specs: []string{"nofolder"}, wantErr: "id=folder"},
		{name: "duplicate ids", specs: []string{"a=one", "a=two"}, wantErr: "more than once"},
		{name: "only selects a configured source", only: []string{"two"}, config: []config.Source{{ID: "one", Path: "a"}, {ID: "two", Path: "b"}}, scoped: true, wantIDs: []string{"two"}},
		{name: "only with an unknown id never reaches the working directory", only: []string{"typo"}, config: configured, scoped: true, wantErr: "not a configured source"},
		{name: "only without configured sources never reaches the working directory", only: []string{"a"}, scoped: true, wantErr: "lists none"},
		{name: "only matches a padded configured id", only: []string{"docs"}, config: []config.Source{{ID: " docs ", Path: "a"}}, scoped: true, wantIDs: []string{"docs"}},
		{name: "only rejects duplicate configured ids", only: []string{"docs"}, config: []config.Source{{ID: "docs", Path: "a"}, {ID: " docs", Path: "b"}}, scoped: true, wantErr: "more than once"},
		{name: "only conflicts with source flags", only: []string{"from-config"}, specs: []string{"a=one"}, config: configured, wantErr: "cannot be combined"},
		{name: "a scoped run without sources never reaches the working directory", scoped: true, wantErr: "needs the sources to refresh"},
		{name: "a github source flag", specs: []string{"docs:github=acme/docs@main"}, wantIDs: []string{"docs"}},
		{name: "a github source flag without a branch", specs: []string{"docs:github=acme/docs"}, wantErr: "owner/name@branch"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sources, err := resolveIndexSources(tc.folders, tc.specs, tc.only, tc.scoped, tc.config)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}

			var got []string
			for _, source := range sources {
				got = append(got, source.ID)
			}
			if strings.Join(got, ",") != strings.Join(tc.wantIDs, ",") {
				t.Fatalf("ids = %v, want %v", got, tc.wantIDs)
			}
		})
	}
}

func TestResolveIndexDBPathNeedsAnExplicitDBForSeveralSources(t *testing.T) {
	several := []indexer.Source{{ID: "a", Folder: "/x/a"}, {ID: "b", Folder: "/x/b"}}

	if _, err := resolveIndexDBPath(several, "", ""); err == nil || !strings.Contains(err.Error(), "--db or db.path") {
		t.Fatalf("err = %v, want a request for --db or db.path", err)
	}
	if got, err := resolveIndexDBPath(several, "idx.db", ""); err != nil || !strings.HasSuffix(got, "idx.db") {
		t.Fatalf("with --db: %q, %v", got, err)
	}
	if got, err := resolveIndexDBPath(several, "", "cfg.db"); err != nil || !strings.HasSuffix(got, "cfg.db") {
		t.Fatalf("with db.path: %q, %v", got, err)
	}

	single, err := resolveIndexDBPath(several[:1], "", "")
	if err != nil || !strings.HasSuffix(strings.ReplaceAll(single, "\\", "/"), "/x/a/"+defaultDBFileName) {
		t.Fatalf("a single source keeps the database in its folder: %q, %v", single, err)
	}
}

func TestResolveIndexDBPathNeedsAnExplicitDBForASingleFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(file, []byte("# Notes\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	sources := []indexer.Source{{ID: "n", Folder: file}}

	if _, err := resolveIndexDBPath(sources, "", ""); err == nil || !strings.Contains(err.Error(), "single file needs --db or db.path") {
		t.Fatalf("err = %v, want a request for --db or db.path", err)
	}
	if got, err := resolveIndexDBPath(sources, "idx.db", ""); err != nil || !strings.HasSuffix(got, "idx.db") {
		t.Fatalf("with --db: %q, %v", got, err)
	}
}

func TestReindexHintNamesTheSources(t *testing.T) {
	if got := reindexHint(nil, "idx.db", ""); got != "eris index <folder> --db idx.db" {
		t.Fatalf("no sources: %q", got)
	}
	if got := reindexHint(indexer.SingleSource("docs"), "idx.db", ""); got != "eris index docs --db idx.db" {
		t.Fatalf("single default source: %q", got)
	}

	got := reindexHint([]indexer.Source{{ID: "a", Folder: "one"}, {ID: "b", Folder: "two"}}, "idx.db", "")
	want := "eris index --source a=one --source b=two --db idx.db"
	if got != want {
		t.Fatalf("several sources: %q, want %q", got, want)
	}
}

func TestReindexHintRepeatsAFlagPerConfluenceSeed(t *testing.T) {
	sources := []indexer.Source{{
		ID: "wiki", Type: indexer.TypeConfluence,
		Seeds: []string{
			"https://t.atlassian.net/wiki/spaces/S/pages/1/One",
			"https://t.atlassian.net/wiki/spaces/S/pages/2/Two",
		},
	}}

	got := reindexHint(sources, "idx.db", "")
	want := "eris index --source wiki:confluence=https://t.atlassian.net/wiki/spaces/S/pages/1/One " +
		"--source wiki:confluence=https://t.atlassian.net/wiki/spaces/S/pages/2/Two --db idx.db"
	if got != want {
		t.Fatalf("hint = %q, want %q", got, want)
	}
}

func TestReindexHintRepeatsAJiraSourceWithItsQuery(t *testing.T) {
	sources := []indexer.Source{{
		ID: "eng", Type: indexer.TypeJira,
		URL: "https://company.atlassian.net", JQL: "project = ENG",
	}}

	got := reindexHint(sources, "idx.db", "")
	want := `eris index --source 'eng:jira=https://company.atlassian.net|project = ENG' --db idx.db`
	if got != want {
		t.Fatalf("hint = %q, want %q", got, want)
	}
}

func TestIndexHintKeepsAScopedRunScopedAndAsksForACrawl(t *testing.T) {
	sources := []indexer.Source{{ID: "a", Folder: "one"}}
	base := reindexHint(sources, "idx.db", "")

	if got := indexHint(sources, "idx.db", "", false); got != base {
		t.Fatalf("unscoped hint = %q, want %q", got, base)
	}

	want := "eris index --source <source-id>=<value> --db idx.db --scoped"
	if got := indexHint(sources, "idx.db", "", true); got != want {
		t.Fatalf("scoped hint = %q, want %q", got, want)
	}
}

func TestStatsHintKeepsTheConfiguredSources(t *testing.T) {
	configured := []config.Source{{ID: "eng", Path: "exports/eng"}, {ID: "support", Path: "exports/support"}}

	got := reindexHint(sourcesFromConfig(configured), "idx.db", "multi.yaml")
	want := "eris index --source eng=exports/eng --source support=exports/support --db idx.db --config multi.yaml"
	if got != want {
		t.Fatalf("hint = %q, want %q", got, want)
	}

	// Nothing configured leaves the placeholder, as before.
	if got := reindexHint(sourcesFromConfig(nil), "idx.db", ""); got != "eris index <folder> --db idx.db" {
		t.Fatalf("unconfigured hint = %q", got)
	}
}
