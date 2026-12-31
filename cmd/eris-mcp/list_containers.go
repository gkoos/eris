package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gkoos/eris/pkg/indexerapi"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// listContainersTool registers eris.list_containers, which lets a model discover the
// containers an index contains instead of guessing container keys for filters.
func listContainersTool(s *server.MCPServer, name string) {
	tool := mcp.NewTool(name,
		mcp.WithDescription("List the container keys present in a local SQLite index, such as the Confluence space keys the documents belong to"),
		mcp.WithString("dbPath",
			mcp.Description("Optional path to SQLite DB. Defaults to ERIS_DB, then the configuration file, then eris.db"),
		),
	)

	s.AddTool(tool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		effectiveDBPath, err := dbPathFor(request.GetArguments())
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		containers, err := listContainers(ctx, effectiveDBPath)
		if err != nil {
			return mcp.NewToolResultError(withBusyGuidance(err.Error(), err)), nil
		}

		payload := map[string]any{
			"schemaVersion": schemaVersion,
			"tool":          name,
			"dbPath":        effectiveDBPath,
			"count":         len(containers),
			"containers":    containers,
		}
		b, _ := json.MarshalIndent(payload, "", "  ")
		return mcp.NewToolResultText(string(b)), nil
	})
}

// listContainers returns every distinct container key in the index, sorted. Sources without
// containers, such as a folder of plain files, contribute none.
func listContainers(ctx context.Context, dbPath string) ([]string, error) {
	trimmed := strings.TrimSpace(dbPath)
	if trimmed == "" {
		return nil, fmt.Errorf("list_containers requires a non-empty --db path")
	}

	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return nil, fmt.Errorf("resolve db path %q: %w", trimmed, err)
	}

	// Refuse a missing file before opening it: sqlite would create an empty database,
	// which hides a mistyped path behind an empty container list.
	if _, err := os.Stat(absPath); err != nil {
		return nil, fmt.Errorf("open index %s: %v; build one with: eris index <folder>", absPath, err)
	}

	containers, err := indexerapi.Containers(ctx, absPath)
	if err != nil {
		return nil, fmt.Errorf("read containers from %s: %w", absPath, err)
	}

	return containers, nil
}
