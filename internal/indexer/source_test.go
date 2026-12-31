package indexer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSourceSpec(t *testing.T) {
	source, err := ParseSourceSpec(" eng = ./exports/eng ")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if source.ID != "eng" || source.Folder != "./exports/eng" || source.Type != "" {
		t.Fatalf("unexpected source: %+v", source)
	}

	// A type may follow the id, so a plain folder can be named explicitly.
	typed, err := ParseSourceSpec("notes:folder=./notes")
	if err != nil || typed.ID != "notes" || typed.Type != TypeFolder || typed.Folder != "./notes" {
		t.Fatalf("typed spec: %+v, %v", typed, err)
	}

	// Only the first '=' separates the id, so a folder may contain one.
	source, err = ParseSourceSpec("a=dir/with=equals")
	if err != nil || source.Folder != "dir/with=equals" {
		t.Fatalf("folder with '=': %+v, %v", source, err)
	}

	if _, err := ParseSourceSpec("no-separator"); err == nil {
		t.Fatal("a value without '=' must be rejected")
	}
}

func TestParseSourceSpecReadsAGitHubSource(t *testing.T) {
	source, err := ParseSourceSpec(" docs : github = acme/docs@feature/x ")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if source.ID != "docs" || source.Type != TypeGitHub || source.Repository != "acme/docs" || source.Branch != "feature/x" {
		t.Fatalf("source = %+v, want the repository and branch", source)
	}
	if source.Folder != "" {
		t.Fatalf("folder = %q, a github source has no local path", source.Folder)
	}

	for _, spec := range []string{"docs:github=acme/docs", "docs:github=acme/docs@", "docs:github=@main"} {
		if _, err := ParseSourceSpec(spec); err == nil || !strings.Contains(err.Error(), "owner/name@branch") {
			t.Fatalf("spec %q: err = %v, want the expected form named", spec, err)
		}
	}
}

func TestParseSourceSpecReadsAPinnedCommit(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	source, err := ParseSourceSpec("docs:github=acme/docs@" + strings.ToUpper(sha))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if source.Repository != "acme/docs" || source.Commit != sha || source.Branch != "" {
		t.Fatalf("source = %+v, want the commit pinned and no branch", source)
	}
}

func TestParseSourceSpecReadsAConfluenceSource(t *testing.T) {
	source, err := ParseSourceSpec(" corp : confluence = https://tenant.atlassian.net/wiki/spaces/DOCS/pages/123 ")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if source.ID != "corp" || source.Type != TypeConfluence || len(source.Seeds) != 1 ||
		source.Seeds[0] != "https://tenant.atlassian.net/wiki/spaces/DOCS/pages/123" {
		t.Fatalf("source = %+v, want one confluence seed", source)
	}
	if source.Folder != "" {
		t.Fatalf("folder = %q, a confluence source has no local path", source.Folder)
	}

	if _, err := ParseSourceSpec("corp:confluence="); err == nil || !strings.Contains(err.Error(), "id:confluence=<seed URL>") {
		t.Fatalf("err = %v, want the expected form named", err)
	}
}

func TestParseSourceSpecReadsAJiraSource(t *testing.T) {
	source, err := ParseSourceSpec(" eng : jira = https://company.atlassian.net | project = ENG AND labels = \"needs triage\" ")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if source.ID != "eng" || source.Type != TypeJira {
		t.Fatalf("source = %+v, want a jira source called eng", source)
	}
	if source.URL != "https://company.atlassian.net" {
		t.Fatalf("url = %q, want the site", source.URL)
	}
	// Everything after the first "|" is the query, "=" signs, spaces and quotes included.
	if want := `project = ENG AND labels = "needs triage"`; source.JQL != want {
		t.Fatalf("jql = %q, want %q", source.JQL, want)
	}
	if source.Folder != "" || source.Repository != "" || len(source.Seeds) != 0 {
		t.Fatalf("source = %+v, a jira source has no path, repository or seeds", source)
	}

	for _, spec := range []string{"eng:jira=", "eng:jira=https://company.atlassian.net", "eng:jira=|project = ENG", "eng:jira=https://company.atlassian.net|"} {
		if _, err := ParseSourceSpec(spec); err == nil || !strings.Contains(err.Error(), "id:jira=<site URL>|<JQL>") {
			t.Fatalf("ParseSourceSpec(%q) err = %v, want the expected form named", spec, err)
		}
	}
}

func TestNormalizeSourcesKeepsTheJiraQueryAndNormalizesTheSite(t *testing.T) {
	const jql = `project = ENG AND summary ~ "login timeout"`
	sources, err := NormalizeSources([]Source{{ID: "a", Type: TypeJira, URL: "  https://Company.Atlassian.net/  ", JQL: "  " + jql + "  "}})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if sources[0].URL != "https://Company.Atlassian.net" {
		t.Fatalf("url = %q, want the site root without the trailing slash", sources[0].URL)
	}
	if sources[0].JQL != jql {
		t.Fatalf("jql = %q, want the query with its inner spacing kept", sources[0].JQL)
	}
}

func TestNormalizeSourcesRejectsBadJiraInput(t *testing.T) {
	cases := map[string]struct {
		source Source
		want   string
	}{
		"no url":                {Source{ID: "a", Type: TypeJira, JQL: "project = ENG"}, "needs a url"},
		"no jql":                {Source{ID: "a", Type: TypeJira, URL: "https://company.atlassian.net"}, "needs a nonempty jql"},
		"blank jql":             {Source{ID: "a", Type: TypeJira, URL: "https://company.atlassian.net", JQL: "   "}, "needs a nonempty jql"},
		"http url":              {Source{ID: "a", Type: TypeJira, URL: "http://company.atlassian.net", JQL: "project = ENG"}, "not an https URL"},
		"url with a path":       {Source{ID: "a", Type: TypeJira, URL: "https://company.atlassian.net/jira", JQL: "project = ENG"}, "site root"},
		"url with credentials":  {Source{ID: "a", Type: TypeJira, URL: "https://user:pw@company.atlassian.net", JQL: "project = ENG"}, "credentials"},
		"url with a query":      {Source{ID: "a", Type: TypeJira, URL: "https://company.atlassian.net?x=1", JQL: "project = ENG"}, "query"},
		"jira with a path":      {Source{ID: "a", Type: TypeJira, URL: "https://company.atlassian.net", JQL: "project = ENG", Folder: "x"}, "no local path"},
		"jira with a branch":    {Source{ID: "a", Type: TypeJira, URL: "https://company.atlassian.net", JQL: "project = ENG", Branch: "main"}, "no repository, branch or commit"},
		"jira with seeds":       {Source{ID: "a", Type: TypeJira, URL: "https://company.atlassian.net", JQL: "project = ENG", Seeds: []string{"https://x"}}, "no crawl seeds"},
		"folder with a url":     {Source{ID: "a", Type: TypeFolder, Folder: "x", URL: "https://company.atlassian.net"}, "no url or jql"},
		"confluence with a jql": {Source{ID: "a", Type: TypeConfluence, Seeds: []string{"https://x"}, JQL: "project = ENG"}, "no url or jql"},
		"github with a url":     {Source{ID: "a", Type: TypeGitHub, Repository: "o/r", Branch: "main", URL: "https://company.atlassian.net"}, "no url or jql"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := NormalizeSources([]Source{tc.source})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestNormalizeSourcesTrimsConfluenceSeeds(t *testing.T) {
	sources, err := NormalizeSources([]Source{{ID: "a", Type: TypeConfluence, Seeds: []string{"  https://t.atlassian.net/wiki/spaces/S/pages/1  ", " "}}})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if len(sources[0].Seeds) != 1 || sources[0].Seeds[0] != "https://t.atlassian.net/wiki/spaces/S/pages/1" {
		t.Fatalf("seeds = %q, want the trimmed seed only", sources[0].Seeds)
	}
}

func TestNormalizeSourcesTrimsAndLowercasesACommit(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	sources, err := NormalizeSources([]Source{{ID: "a", Type: TypeGitHub, Repository: "o/r", Commit: "  " + strings.ToUpper(sha) + "  "}})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if sources[0].Commit != sha || sources[0].Branch != "" {
		t.Fatalf("source = %+v, want the lowercased commit", sources[0])
	}
}

func TestNormalizeSourcesRejectsBadInput(t *testing.T) {
	cases := map[string]struct {
		sources []Source
		want    string
	}{
		"empty list":                    {nil, "at least one source"},
		"missing id":                    {[]Source{{Folder: "x"}}, "no id"},
		"slash in id":                   {[]Source{{ID: "a/b", Folder: "x"}}, "may only use"},
		"equals in id":                  {[]Source{{ID: "a=b", Folder: "x"}}, "may only use"},
		"leading dash":                  {[]Source{{ID: "-a", Folder: "x"}}, "may only use"},
		"too long":                      {[]Source{{ID: strings.Repeat("a", 65), Folder: "x"}}, "longer than"},
		"duplicate id":                  {[]Source{{ID: "a", Folder: "x"}, {ID: "a", Folder: "y"}}, "more than once"},
		"unknown type":                  {[]Source{{ID: "a", Type: "sharepoint", Folder: "x"}}, "unsupported type"},
		"old files name":                {[]Source{{ID: "a", Type: "files", Folder: "x"}}, "unsupported type"},
		"missing folder":                {[]Source{{ID: "a"}}, "no type and no path"},
		"local type without a path":     {[]Source{{ID: "a", Type: TypeFolder}}, "no path"},
		"folder with a repository":      {[]Source{{ID: "a", Type: TypeFolder, Folder: "x", Repository: "o/r"}}, "no repository, branch or commit"},
		"folder with seeds":             {[]Source{{ID: "a", Type: TypeFolder, Folder: "x", Seeds: []string{"https://x"}}}, "no crawl seeds"},
		"folder with a commit":          {[]Source{{ID: "a", Type: TypeFolder, Folder: "x", Commit: "0123456789abcdef0123456789abcdef01234567"}}, "no repository, branch or commit"},
		"github with a path":            {[]Source{{ID: "a", Type: TypeGitHub, Folder: "x", Repository: "o/r", Branch: "main"}}, "no local path"},
		"github without a branch":       {[]Source{{ID: "a", Type: TypeGitHub, Repository: "o/r"}}, "needs a branch or a commit"},
		"github without a repository":   {[]Source{{ID: "a", Type: TypeGitHub, Branch: "main"}}, "needs a repository"},
		"github with branch and commit": {[]Source{{ID: "a", Type: TypeGitHub, Repository: "o/r", Branch: "main", Commit: "0123456789abcdef0123456789abcdef01234567"}}, "branch or a commit, not both"},
		"github with a short commit":    {[]Source{{ID: "a", Type: TypeGitHub, Repository: "o/r", Commit: "0123abc"}}, "full 40-character SHA"},
		"confluence without seeds":      {[]Source{{ID: "a", Type: TypeConfluence}}, "at least one crawl seed"},
		"confluence with a branch":      {[]Source{{ID: "a", Type: TypeConfluence, Branch: "main", Seeds: []string{"https://x"}}}, "no repository, branch or commit"},
		"confluence with a bad seed":    {[]Source{{ID: "a", Type: TypeConfluence, Seeds: []string{"not a url"}}}, "not a valid URL"},
		"confluence with no host":       {[]Source{{ID: "a", Type: TypeConfluence, Seeds: []string{"https://"}}}, "not a valid URL"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := NormalizeSources(tc.sources)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestNormalizeSourceIdentitiesInfersNoType(t *testing.T) {
	crawled := t.TempDir()
	if err := os.WriteFile(filepath.Join(crawled, MetadataFileName), []byte("{}"), 0o644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}

	sources, err := NormalizeSourceIdentities([]Source{{ID: "crawl", Folder: crawled}})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if sources[0].Type != "" || !filepath.IsAbs(sources[0].Folder) {
		t.Fatalf("source = %+v, want no inferred type and an absolute folder", sources[0])
	}
}

func TestNormalizeSourcesDetectsTheTypeAndAbsolutizesFolders(t *testing.T) {
	crawled := t.TempDir()
	if err := os.WriteFile(filepath.Join(crawled, MetadataFileName), []byte("{}"), 0o644); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	notes := t.TempDir()

	file := filepath.Join(notes, "one.md")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	sources, err := NormalizeSources([]Source{
		{ID: "crawl", Folder: crawled},
		{ID: "notes", Folder: notes},
		{ID: "forced", Type: TypeFolder, Folder: crawled},
		{ID: "single", Folder: file},
	})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}

	for i, want := range []string{TypeConfluence2md, TypeFolder, TypeFolder, TypeFile} {
		if sources[i].Type != want {
			t.Fatalf("source %s type = %q, want %q", sources[i].ID, sources[i].Type, want)
		}
	}

	relative, err := NormalizeSources([]Source{{ID: "eng.v2_x-1", Folder: "relative"}})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if !strings.HasSuffix(strings.ReplaceAll(relative[0].Folder, "\\", "/"), "/relative") || relative[0].Folder == "relative" {
		t.Fatalf("folder was not made absolute: %q", relative[0].Folder)
	}
}
