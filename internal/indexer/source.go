package indexer

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Source types an index can read.
const (
	// TypeFile is a single local file.
	TypeFile = "file"
	// TypeFolder is a plain folder of Markdown and text files.
	TypeFolder = "folder"
	// TypeConfluence2md is a folder of crawler output with a metadata.json.
	TypeConfluence2md = "confluence2md"
	// TypeConfluence is a direct Confluence crawl.
	TypeConfluence = "confluence"
	// TypeGitHub is a GitHub repository branch.
	TypeGitHub = "github"
	// TypeJira is a Jira Cloud site read through a JQL query.
	TypeJira = "jira"
)

// IsLocalType reports whether a type reads a local path. A local source retains an
// earlier version of an item that fails to read; a remote one removes it.
func IsLocalType(sourceType string) bool {
	switch sourceType {
	case TypeFile, TypeFolder, TypeConfluence2md:
		return true
	}

	return false
}

// IsKnownType reports whether sourceType is one of the source types this build knows.
func IsKnownType(sourceType string) bool {
	return IsLocalType(sourceType) || sourceType == TypeConfluence || sourceType == TypeGitHub || sourceType == TypeJira
}

// IsIndexableType reports whether this build can read the type.
func IsIndexableType(sourceType string) bool {
	return IsKnownType(sourceType)
}

// DefaultSourceID names the source created for a single folder given without an id.
const DefaultSourceID = "default"

// maxSourceIDLength keeps ids short enough to read in result paths and flags.
const maxSourceIDLength = 64

// sourceIDPattern keeps ids safe inside document ids, which join them to page keys
// with a slash, and inside a --source value, which joins them to a folder with '='.
var sourceIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// commitSHAPattern matches a full commit SHA-1; a github source pinned to a commit is given one of these instead of a branch.
var commitSHAPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// Source is one folder an index is built from. Its id namespaces every document it
// contributes, so two sources can hold pages with the same key without colliding.
type Source struct {
	ID   string
	Type string
	// Folder is the local path of a file, folder or confluence2md source.
	Folder string
	// Repository ("owner/name") identifies a github source, with the Branch it tracks or
	// the Commit it is pinned to; a source names one of the two.
	Repository string
	Branch     string
	Commit     string
	// Seeds are the start URLs of a confluence crawl.
	Seeds []string
	// URL is the Jira Cloud site root of a jira source, and JQL the query that selects its
	// issues. Neither is used by any other type.
	URL string
	JQL string
}

// SingleSource is the source list for one folder passed without an id. Its type is
// detected from the folder when the list is normalised.
func SingleSource(folder string) []Source {
	return []Source{{ID: DefaultSourceID, Folder: folder}}
}

// ParseSourceSpec reads an "id=folder" or "id:type=folder" flag value. Without a type,
// the type is detected from the folder. A github source carries no folder, so it is written
// "id:github=owner/name@branch", or "id:github=owner/name@<commit sha>" to pin one commit.
// A confluence source carries one seed URL per flag:
// "id:confluence=https://site/spaces/S/pages/123".
func ParseSourceSpec(spec string) (Source, error) {
	name, input, found := strings.Cut(spec, "=")
	if !found {
		return Source{}, fmt.Errorf("source %q must be written id=folder, id:type=folder, id:github=owner/name@branch or id:github=owner/name@<commit sha> or id:confluence=<seed URL>", spec)
	}

	id, sourceType, _ := strings.Cut(name, ":")
	source := Source{ID: strings.TrimSpace(id), Type: strings.TrimSpace(sourceType)}
	input = strings.TrimSpace(input)

	if source.Type == TypeGitHub {
		repository, ref, ok := strings.Cut(input, "@")
		if !ok || strings.TrimSpace(repository) == "" || strings.TrimSpace(ref) == "" {
			return Source{}, fmt.Errorf("source %q of type github must be written id:github=owner/name@branch or id:github=owner/name@<commit sha>", spec)
		}
		source.Repository = strings.TrimSpace(repository)
		// A full commit SHA pins the source; anything else names a branch.
		if commitSHAPattern.MatchString(strings.TrimSpace(ref)) {
			source.Commit = strings.ToLower(strings.TrimSpace(ref))
		} else {
			source.Branch = strings.TrimSpace(ref)
		}

		return source, nil
	}
	if source.Type == TypeConfluence {
		if input == "" {
			return Source{}, fmt.Errorf("source %q of type confluence must be written id:confluence=<seed URL>", spec)
		}
		source.Seeds = []string{input}

		return source, nil
	}
	if source.Type == TypeJira {
		// Only the first "=" split the id from the value, so "=" signs inside the JQL are
		// part of the query. The first "|" separates the site URL from the JQL.
		siteURL, jql, ok := strings.Cut(input, "|")
		if !ok || strings.TrimSpace(siteURL) == "" || strings.TrimSpace(jql) == "" {
			return Source{}, fmt.Errorf("source %q of type jira must be written id:jira=<site URL>|<JQL>", spec)
		}
		source.URL = strings.TrimSpace(siteURL)
		source.JQL = strings.TrimSpace(jql)

		return source, nil
	}

	source.Folder = input

	return source, nil
}

// normalizeJiraSiteURL checks that a Jira source names an https site root and nothing else:
// Jira is reached at the site, not at an API path, and a URL carrying credentials, a query
// or a fragment is refused rather than stored. The site is stored without a trailing slash,
// so the same site is written one way whatever the caller typed.
func normalizeJiraSiteURL(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" {
		return "", fmt.Errorf("%q is not an https URL", raw)
	}
	if parsed.User != nil {
		return "", errors.New("must not carry credentials")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("must not carry a query or a fragment")
	}
	if path := strings.TrimRight(parsed.Path, "/"); path != "" {
		return "", fmt.Errorf("must name the site root, not the path %q", path)
	}

	return "https://" + parsed.Host, nil
}

// DetectType reads the type of a new local path that was given none: a crawler output
// folder carries a metadata.json, a regular file is a file, and anything else is a
// plain folder. It must not run for a source whose type is already known.
func DetectType(path string) string {
	info, err := os.Stat(path)
	if err == nil && !info.IsDir() {
		return TypeFile
	}
	if info, err := os.Stat(filepath.Join(path, MetadataFileName)); err == nil && !info.IsDir() {
		return TypeConfluence2md
	}

	return TypeFolder
}

// validateKind checks the fields a type needs and rejects those that belong to another.
func validateKind(source Source) error {
	local := IsLocalType(source.Type)
	switch {
	case local && source.Folder == "":
		return fmt.Errorf("source %q has no path", source.ID)
	case !local && source.Folder != "":
		return fmt.Errorf("source %q of type %q takes no local path", source.ID, source.Type)
	case source.Type != TypeGitHub && (source.Repository != "" || source.Branch != "" || source.Commit != ""):
		return fmt.Errorf("source %q of type %q takes no repository, branch or commit", source.ID, source.Type)
	case source.Type != TypeConfluence && len(source.Seeds) > 0:
		return fmt.Errorf("source %q of type %q takes no crawl seeds", source.ID, source.Type)
	case source.Type == TypeGitHub && source.Repository == "":
		return fmt.Errorf("source %q needs a repository", source.ID)
	case source.Type == TypeGitHub && source.Branch != "" && source.Commit != "":
		return fmt.Errorf("source %q takes a branch or a commit, not both", source.ID)
	case source.Type == TypeGitHub && source.Branch == "" && source.Commit == "":
		return fmt.Errorf("source %q needs a branch or a commit", source.ID)
	case source.Type == TypeGitHub && source.Commit != "" && !commitSHAPattern.MatchString(source.Commit):
		return fmt.Errorf("source %q commit %q must be a full 40-character SHA", source.ID, source.Commit)
	case source.Type == TypeConfluence && len(source.Seeds) == 0:
		return fmt.Errorf("source %q needs at least one crawl seed", source.ID)
	case source.Type == TypeJira && source.URL == "":
		return fmt.Errorf("source %q needs a url", source.ID)
	case source.Type == TypeJira && source.JQL == "":
		return fmt.Errorf("source %q needs a nonempty jql", source.ID)
	case source.Type != TypeJira && (source.URL != "" || source.JQL != ""):
		return fmt.Errorf("source %q of type %q takes no url or jql", source.ID, source.Type)
	}
	for _, seed := range source.Seeds {
		parsed, err := url.Parse(seed)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return fmt.Errorf("source %q crawl seed %q is not a valid URL", source.ID, seed)
		}
	}

	return nil
}

// normalizeSeeds trims every seed and drops the empty ones, keeping a nil list nil.
func normalizeSeeds(seeds []string) []string {
	if seeds == nil {
		return nil
	}
	out := make([]string, 0, len(seeds))
	for _, seed := range seeds {
		if trimmed := strings.TrimSpace(seed); trimmed != "" {
			out = append(out, trimmed)
		}
	}

	return out
}

// NormalizeSources checks every source, detects the type of those that have none, and
// returns the list with folders made absolute. An id may appear once. Detection is for a
// source the index has never seen: a caller that may be refreshing a known source resolves
// its committed type first, or uses NormalizeSourceIdentities and leaves the type to the
// index service.
func NormalizeSources(sources []Source) ([]Source, error) {
	return normalizeSources(sources, true)
}

// NormalizeSourceIdentities does what NormalizeSources does except that a source without a
// type keeps none, so nothing is inferred from the path before the index can say which
// type the source already has.
func NormalizeSourceIdentities(sources []Source) ([]Source, error) {
	return normalizeSources(sources, false)
}

func normalizeSources(sources []Source, detect bool) ([]Source, error) {
	if len(sources) == 0 {
		return nil, fmt.Errorf("at least one source is required")
	}

	normalized := make([]Source, 0, len(sources))
	seen := make(map[string]bool, len(sources))
	for _, source := range sources {
		source.ID = strings.TrimSpace(source.ID)
		source.Type = strings.TrimSpace(source.Type)
		source.Folder = strings.TrimSpace(source.Folder)
		source.Seeds = normalizeSeeds(source.Seeds)

		switch {
		case source.ID == "":
			return nil, fmt.Errorf("a source has no id")
		case len(source.ID) > maxSourceIDLength:
			return nil, fmt.Errorf("source id %q is longer than %d characters", source.ID, maxSourceIDLength)
		case !sourceIDPattern.MatchString(source.ID):
			return nil, fmt.Errorf("source id %q may only use letters, digits, '.', '_' and '-', and must start with a letter or digit", source.ID)
		case seen[source.ID]:
			return nil, fmt.Errorf("source id %q is used more than once", source.ID)
		case source.Type != "" && !IsKnownType(source.Type):
			return nil, fmt.Errorf("source %q has unsupported type %q", source.ID, source.Type)
		}
		seen[source.ID] = true

		source.Repository = strings.TrimSpace(source.Repository)
		source.Branch = strings.TrimSpace(source.Branch)
		source.Commit = strings.ToLower(strings.TrimSpace(source.Commit))
		// A Jira source's URL is normalised to the site root it names, and its JQL keeps
		// its inner spacing, quotes and "=" signs; only the surrounding whitespace goes.
		source.URL = strings.TrimSpace(source.URL)
		source.JQL = strings.TrimSpace(source.JQL)
		if source.Type == TypeJira && source.URL != "" {
			siteURL, err := normalizeJiraSiteURL(source.URL)
			if err != nil {
				return nil, fmt.Errorf("source %q url %w", source.ID, err)
			}
			source.URL = siteURL
		}
		if source.Type == "" && detect {
			if source.Folder == "" {
				return nil, fmt.Errorf("source %q has no type and no path to detect one from", source.ID)
			}
			// Detection runs on the path as given, before it is made absolute.
			source.Type = DetectType(source.Folder)
		}
		if source.Type != "" {
			if err := validateKind(source); err != nil {
				return nil, err
			}
		} else if source.Folder == "" {
			return nil, fmt.Errorf("source %q has no path", source.ID)
		}

		if source.Folder != "" {
			absolute, err := filepath.Abs(source.Folder)
			if err != nil {
				return nil, fmt.Errorf("resolve folder of source %q: %w", source.ID, err)
			}
			source.Folder = absolute
		}

		normalized = append(normalized, source)
	}

	return normalized, nil
}
