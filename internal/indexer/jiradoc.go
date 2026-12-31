package indexer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/gkoos/eris/connectors/atlassian/adf"
	"github.com/gkoos/eris/connectors/jira"
)

// jiraADF renders one ADF body — an issue description or a comment — into Markdown. An absent
// or null body is valid and renders nothing. A present body must carry the ADF document root
// and a content array before it is rendered: the shared renderer treats a structurally
// invalid object as empty Markdown, which would silently truncate an issue.
func jiraADF(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	var document adf.ADFDoc
	if err := json.Unmarshal(trimmed, &document); err != nil {
		return "", fmt.Errorf("not an ADF document: %w", err)
	}
	if document.Type != "doc" || document.Content == nil {
		return "", errors.New("not an ADF document: expected a doc with a content array")
	}

	return adf.ToMarkdown(string(trimmed))
}

// jiraDocument maps one acquired issue, with its visible comments, into the normalized
// document contract. It builds one deterministic Markdown document in memory: the title
// heading, a fixed-order header of the semantic fields, the description and the comments.
// Anything missing is omitted rather than printed as a default.
func jiraDocument(source Source, issue jira.Issue, comments []jira.Comment, chunkSize int, overlap int) (DocumentInput, error) {
	fields := issue.Fields
	key := strings.TrimSpace(issue.Key)
	title := jiraTitle(issue)
	site := strings.TrimSuffix(strings.TrimSpace(source.URL), "/")

	description, err := jiraADF(fields.Description)
	if err != nil {
		return DocumentInput{}, fmt.Errorf("description: %w", err)
	}
	description = strings.TrimSpace(description)

	type renderedComment struct {
		heading string
		body    string
	}
	rendered := make([]renderedComment, 0, len(comments))
	for _, comment := range comments {
		body, err := jiraADF(comment.Body)
		if err != nil {
			return DocumentInput{}, fmt.Errorf("comment %s: %w", comment.ID, err)
		}
		body = strings.TrimSpace(body)
		if body == "" {
			// A comment with no readable content adds nothing to search and no heading.
			continue
		}
		author := ""
		if comment.Author != nil {
			author = strings.TrimSpace(comment.Author.DisplayName)
		}
		created, _ := jira.Timestamp(comment.Created)
		rendered = append(rendered, renderedComment{heading: commentHeading(author, created), body: body})
	}

	var text strings.Builder
	text.WriteString("# " + title + "\n")
	if header := jiraHeader(fields); len(header) > 0 {
		text.WriteString("\n" + strings.Join(header, "\n") + "\n")
	}
	if description != "" {
		text.WriteString("\n## Description\n\n" + description + "\n")
	}
	if len(rendered) > 0 {
		text.WriteString("\n## Comments\n")
		for _, comment := range rendered {
			text.WriteString("\n### " + comment.heading + "\n\n" + comment.body + "\n")
		}
	}

	clean := normalizeContent(text.String())
	docID := source.ID + "/" + issue.ID.String()
	sections := storedSections(splitSections(clean))
	chunks := chunkInputs(docID, chunkSections(sections, chunkSize, overlap))

	updated, _ := jira.Timestamp(fields.Updated)
	created, _ := jira.Timestamp(fields.Created)

	containerKey := ""
	if fields.Project != nil {
		containerKey = strings.TrimSpace(fields.Project.Key)
	}
	sourceURL := ""
	if key != "" && site != "" {
		sourceURL = site + "/browse/" + url.PathEscape(key)
	}
	parentID := ""
	if fields.Parent != nil {
		parentID = fields.Parent.ID.String()
	}
	createdBy := ""
	if fields.Creator != nil {
		createdBy = strings.TrimSpace(fields.Creator.DisplayName)
	}

	return DocumentInput{
		ID:           docID,
		ExternalID:   issue.ID.String(),
		SourceID:     source.ID,
		SourceType:   source.Type,
		Title:        title,
		ContainerKey: containerKey,
		SourceURL:    sourceURL,
		ModifiedAt:   updated,
		ContentHash:  ContentHash(clean),
		Revision:     updated,
		Metadata: Metadata{
			Host:          jiraHost(site),
			ParentID:      parentID,
			CreatedAt:     created,
			CreatedByName: createdBy,
			Attachments:   len(fields.Attachments),
			Comments:      len(comments),
			Attributes:    normalizeAttributes(jiraAttributes(issue)),
		},
		Content:  clean,
		Sections: sectionInputs(sections),
		Chunks:   chunks,
	}, nil
}

// jiraTitle is the issue key and summary, which is also the document's first heading.
func jiraTitle(issue jira.Issue) string {
	key := strings.TrimSpace(issue.Key)
	summary := strings.TrimSpace(issue.Fields.Summary)
	switch {
	case key != "" && summary != "":
		return key + " — " + summary
	case key != "":
		return key
	case summary != "":
		return summary
	default:
		return "Issue " + issue.ID.String()
	}
}

// commentHeading identifies a comment by its author and creation time, whichever are known.
func commentHeading(author string, created string) string {
	parts := make([]string, 0, 2)
	if author != "" {
		parts = append(parts, author)
	}
	if created != "" {
		parts = append(parts, created)
	}
	if len(parts) == 0 {
		return "Comment"
	}

	return strings.Join(parts, " — ")
}

// jiraHost is the site's host name, which is what the metadata records; an API gateway host
// is never recorded as the host of a document.
func jiraHost(site string) string {
	parsed, err := url.Parse(site)
	if err != nil {
		return ""
	}

	return parsed.Host
}
