package main

import (
	"os"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func TestMCPReference(t *testing.T) {
	data, err := os.ReadFile("../../docs/reference/mcp.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	for _, tool := range tools {
		if !strings.Contains(doc, "### `eris."+tool.suffix+"`") {
			t.Errorf("missing MCP reference section for %s", tool.suffix)
		}
	}
	_, search, _ := strings.Cut(doc, "### `eris.search`")
	search, _, _ = strings.Cut(search, "\n### ")
	for name := range mcp.NewTool("search", searchArgumentOptions()...).InputSchema.Properties {
		if !strings.Contains(search, "`"+name+"`") {
			t.Errorf("undocumented search argument %s", name)
		}
	}
}
