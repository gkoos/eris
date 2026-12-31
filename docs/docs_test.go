package docs_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gkoos/eris/internal/query"
)

func TestDocumentation(t *testing.T) {
	paths := []string{"../README.md", "../CONTRIBUTING.md", "../cmd/eris-mcp/README.md", "../connectors/README.md"}
	for _, pattern := range []string{"*.md", "*/*.md"} {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, files...)
	}
	link := regexp.MustCompile("\\]\\(([^) :]+)\\)")
	jsonBlock := regexp.MustCompile("(?s)```json\n(.*?)\n```")
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		doc := strings.ReplaceAll(string(data), "\r\n", "\n")
		for _, match := range link.FindAllStringSubmatch(doc, -1) {
			target, anchor, _ := strings.Cut(match[1], "#")
			file := path
			if target != "" {
				file = filepath.Join(filepath.Dir(path), target)
			}
			if _, err := os.Stat(file); err != nil {
				t.Errorf("%s: %v", path, err)
			} else if anchor != "" && filepath.Ext(file) == ".md" {
				checkAnchor(t, path, file, anchor)
			}
		}
		for _, match := range jsonBlock.FindAllStringSubmatch(doc, -1) {
			if !json.Valid([]byte(match[1])) {
				t.Errorf("%s: invalid JSON example %.60s", path, match[1])
			}
		}
	}
}

// The guides use simple GitHub heading slugs and explicit legacy anchors.
var punctuation = regexp.MustCompile("[^a-z0-9_ -]")

func checkAnchor(t *testing.T, from, file, anchor string) {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "id=\""+anchor+"\"") {
		return
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.HasPrefix(line, "#") {
			title := strings.ToLower(strings.TrimSpace(line))
			slug := strings.TrimSpace(punctuation.ReplaceAllString(title, ""))
			if strings.ReplaceAll(slug, " ", "-") == anchor {
				return
			}
		}
	}
	t.Errorf("%s: missing anchor %s#%s", from, file, anchor)
}

func TestCLIReference(t *testing.T) {
	data, err := os.ReadFile("reference/cli.md")
	if err != nil {
		t.Fatal(err)
	}
	var columns, tables int
	for line := range strings.SplitSeq(string(data), "\n") {
		if !strings.HasPrefix(line, "|") {
			columns = 0
			continue
		}
		width := strings.Count(strings.ReplaceAll(line, "\\|", ""), "|")
		if columns == 0 {
			tables++
			columns = width
		} else if columns != width {
			t.Errorf("inconsistent table width in %s", line)
		}
		if strings.Contains(line, "`--facets LIST`") {
			for _, dimension := range query.FacetDimensions {
				if !strings.Contains(line, "`"+dimension+"`") {
					t.Errorf("missing facet %s", dimension)
				}
			}
		}
	}
	if tables < 8 {
		t.Errorf("expected command and option tables, found %d", tables)
	}
}
