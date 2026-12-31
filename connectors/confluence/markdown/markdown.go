// Package markdown renders Confluence content as Markdown for the indexer. The Atlassian
// Document Format renderer itself lives in connectors/atlassian/adf, shared with the Jira
// connector; this package keeps the Confluence comment rendering and the entry point
// Confluence callers already use.
package markdown

import (
	"github.com/gkoos/eris/connectors/atlassian/adf"
)

// ToMarkdown converts Confluence ADF JSON to Markdown.
func ToMarkdown(adfJSON string) (string, error) {
	return adf.ToMarkdown(adfJSON)
}
