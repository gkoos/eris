package indexer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/gkoos/eris/connectors/acquire"
	"github.com/gkoos/eris/connectors/jira"
)

// JiraSource is what the indexer needs from the Jira connector: the complete listing of one
// JQL query and the visible comments of an issue.
type JiraSource interface {
	Search(ctx context.Context, jql string) ([]jira.Issue, error)
	Comments(ctx context.Context, issue jira.Issue) ([]jira.Comment, error)
}

// JiraEvent is one progress message from a Jira acquisition, sent once per issue. The service
// forwards it through the existing crawl progress event.
type JiraEvent struct {
	DocumentID string
	Status     string
	Message    string
}

// JiraLoad is what a jira source needs besides its configuration: the client bound to the
// source's site and an optional progress callback.
type JiraLoad struct {
	Client  JiraSource
	OnEvent func(JiraEvent)
}

// loadJira reads one Jira source: it lists every issue the configured JQL query selects and
// renders each one with its visible comments. A listing failure is a failure of the whole
// source, so a partial or empty answer never looks like a complete one and the caller prunes
// nothing. An issue that cannot be read on its own — a comment listing that fails for it, a
// body that is not an ADF document — is counted as failed and left out of the corpus, so the
// existing remote-item policy removes its earlier copy and retries it next sync.
func loadJira(ctx context.Context, source Source, chunkSize int, overlap int, opts LoadOptions) (Corpus, error) {
	if opts.Jira == nil || opts.Jira.Client == nil {
		return Corpus{}, fmt.Errorf("source %q has no Jira client", source.ID)
	}
	load := opts.Jira
	chunkSize, overlap = normalizeChunking(chunkSize, overlap)

	issues, err := load.Client.Search(ctx, source.JQL)
	if err != nil {
		return Corpus{}, &acquire.SourceError{Root: source.URL, Err: fmt.Errorf("list issues: %w", err)}
	}

	docs := make([]DocumentInput, 0, len(issues))
	var warnings []string
	checked, failed := 0, 0
	seen := make(map[string]bool, len(issues))
	for _, issue := range issues {
		if err := ctx.Err(); err != nil {
			return Corpus{}, err
		}
		id := issue.ID.String()
		if id == "" {
			failed++
			warnings = append(warnings, "an issue came back without an id and was skipped")
			continue
		}
		if seen[id] {
			// The same issue listed twice is one document.
			continue
		}
		seen[id] = true
		checked++

		comments, err := load.Client.Comments(ctx, issue)
		if err != nil {
			if ctx.Err() != nil || jiraSourceWideError(err) {
				return Corpus{}, &acquire.SourceError{Root: source.URL, Err: fmt.Errorf("read comments of issue %s: %w", id, err)}
			}
			failed++
			warnings = append(warnings, fmt.Sprintf("%s: comments could not be read: %v", id, err))
			continue
		}
		doc, err := jiraDocument(source, issue, comments, chunkSize, overlap)
		if err != nil {
			failed++
			warnings = append(warnings, fmt.Sprintf("%s: %v", id, err))
			continue
		}
		docs = append(docs, doc)
		if load.OnEvent != nil {
			load.OnEvent(JiraEvent{DocumentID: doc.ID, Status: "fetched", Message: issue.Key})
		}
	}

	return Corpus{
		Documents: docs,
		Crawl:     CrawlInfo{PageCount: len(docs)},
		Checked:   checked,
		Failed:    failed,
		Warnings:  warnings,
	}, nil
}

// jiraSourceWideError reports whether a Jira error concerns the whole source rather than one
// issue. A rejected credential or a 403, a rate limit, a server error and a transport failure
// are source-wide: the same condition would hit every issue, and treating it as an issue
// failure would delete document after document. A 400 or 404 for one issue, or a malformed
// answer for it, is that issue's alone. A cancelled context always aborts.
func jiraSourceWideError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}

	var apiErr *jira.APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusUnauthorized ||
			apiErr.StatusCode == http.StatusForbidden ||
			apiErr.StatusCode == http.StatusTooManyRequests ||
			apiErr.StatusCode >= 500
	}

	var syntax *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &syntax) || errors.As(err, &typeErr) || errors.Is(err, io.ErrUnexpectedEOF) {
		return false
	}

	return true
}
