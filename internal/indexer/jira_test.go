package indexer

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/gkoos/eris/connectors/jira"
)

// adfParagraph is a minimal valid ADF document holding one paragraph of text.
func adfParagraph(text string) json.RawMessage {
	return json.RawMessage(`{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":` + strconv.Quote(text) + `}]}]}`)
}

func jiraSource() Source {
	return Source{ID: "eng", Type: TypeJira, URL: "https://company.atlassian.net", JQL: "project = ENG"}
}

func TestJiraDocumentMapsAndRendersAnIssue(t *testing.T) {
	issue := jira.Issue{
		ID: "10452", Key: "ENG-123",
		Fields: jira.IssueFields{
			Summary:        "Fix authentication timeout",
			Description:    adfParagraph("Authentication requests fail when refreshing tokens."),
			Project:        &jira.Named{Key: "ENG"},
			IssueType:      &jira.Named{Name: "Bug"},
			Status:         &jira.Status{Name: "Closed", StatusCategory: &jira.Named{Key: "done"}},
			Priority:       &jira.Named{Name: "High"},
			Resolution:     &jira.Named{Name: "Fixed"},
			ResolutionDate: "2026-12-15T09:00:00.000+0000",
			Assignee:       &jira.Person{DisplayName: "Alice"},
			Reporter:       &jira.Person{DisplayName: "Bob"},
			Creator:        &jira.Person{DisplayName: "Bob"},
			Created:        "2026-12-01T08:00:00.000+0000",
			Updated:        "2026-12-15T10:00:00.000+0000",
			Parent:         &jira.Parent{ID: "10000"},
			Labels:         []string{"resilience", "backend"},
			Components:     []jira.Named{{Name: "API"}, {Name: "Authentication"}},
			Attachments:    []jira.Attachment{{ID: "1"}},
		},
	}
	comments := []jira.Comment{{
		ID: "c1", Author: &jira.Person{DisplayName: "Alice"}, Created: "2026-12-15T09:00:00.000+0000",
		Body: adfParagraph("Moving the refresh outside the retry loop resolves the issue."),
	}}

	doc, err := jiraDocument(jiraSource(), issue, comments, DefaultChunkSize, DefaultChunkOverlap)
	if err != nil {
		t.Fatalf("document: %v", err)
	}

	if doc.ID != "eng/10452" || doc.ExternalID != "10452" || doc.SourceID != "eng" || doc.SourceType != TypeJira {
		t.Fatalf("identity = %s/%s/%s/%s, want eng/10452", doc.ID, doc.ExternalID, doc.SourceID, doc.SourceType)
	}
	if doc.Title != "ENG-123 — Fix authentication timeout" || doc.ContainerKey != "ENG" {
		t.Fatalf("title = %q, container = %q", doc.Title, doc.ContainerKey)
	}
	if doc.SourceURL != "https://company.atlassian.net/browse/ENG-123" || doc.CanonicalURL != "" || doc.LocalPath != "" {
		t.Fatalf("urls = %q / %q, path = %q", doc.SourceURL, doc.CanonicalURL, doc.LocalPath)
	}
	if doc.Revision != "2026-12-15T10:00:00Z" || doc.ModifiedAt != "2026-12-15T10:00:00Z" {
		t.Fatalf("revision = %q, modified = %q, want the updated time in UTC", doc.Revision, doc.ModifiedAt)
	}
	if doc.Metadata.Host != "company.atlassian.net" || doc.Metadata.ParentID != "10000" ||
		doc.Metadata.CreatedAt != "2026-12-01T08:00:00Z" || doc.Metadata.CreatedByName != "Bob" ||
		doc.Metadata.ModifiedByName != "" || doc.Metadata.Attachments != 1 || doc.Metadata.Comments != 1 {
		t.Fatalf("metadata = %+v", doc.Metadata)
	}

	wantAttributes := map[string]any{
		attrIssueKey: "ENG-123", attrIssueType: "Bug", attrStatus: "Closed", attrStatusCategory: "done",
		attrPriority: "High", attrResolution: "Fixed", attrResolvedAt: "2026-12-15T09:00:00Z",
		attrAssignee: "Alice", attrReporter: "Bob",
		attrLabels:     []string{"backend", "resilience"},
		attrComponents: []string{"API", "Authentication"},
	}
	if !reflect.DeepEqual(doc.Metadata.Attributes, wantAttributes) {
		t.Fatalf("attributes = %+v, want %+v", doc.Metadata.Attributes, wantAttributes)
	}

	for _, want := range []string{
		"# ENG-123 — Fix authentication timeout",
		"Type: Bug\nStatus: Closed\nResolution: Fixed\nPriority: High\nComponents: API, Authentication\nLabels: backend, resilience",
		"## Description\n\nAuthentication requests fail when refreshing tokens.",
		"## Comments\n\n### Alice — 2026-12-15T09:00:00Z\n\nMoving the refresh outside the retry loop resolves the issue.",
	} {
		if !strings.Contains(doc.Content, want) {
			t.Fatalf("content = %q, want it to contain %q", doc.Content, want)
		}
	}
	// Administrative fields stay metadata only.
	for _, unwanted := range []string{"Assignee", "Reporter", "statusCategory", "resolvedAt", "Bob"} {
		if strings.Contains(doc.Content, unwanted) {
			t.Fatalf("content = %q, must not carry %q", doc.Content, unwanted)
		}
	}
	if len(doc.Chunks) == 0 || len(doc.Sections) == 0 {
		t.Fatal("want sections and chunks")
	}
}

func TestJiraDocumentOmitsWhatTheIssueDoesNotReport(t *testing.T) {
	issue := jira.Issue{ID: "7", Key: "ENG-7", Fields: jira.IssueFields{Summary: "Summary only"}}

	doc, err := jiraDocument(jiraSource(), issue, nil, DefaultChunkSize, DefaultChunkOverlap)
	if err != nil {
		t.Fatalf("document: %v", err)
	}
	if doc.Content != "# ENG-7 — Summary only" {
		t.Fatalf("content = %q, want only the title heading", doc.Content)
	}
	if !reflect.DeepEqual(doc.Metadata.Attributes, map[string]any{attrIssueKey: "ENG-7"}) {
		t.Fatalf("attributes = %+v, want only the issue key", doc.Metadata.Attributes)
	}
	if doc.Revision != "" || doc.ModifiedAt != "" || doc.SourceURL != "https://company.atlassian.net/browse/ENG-7" {
		t.Fatalf("revision = %q, modified = %q, url = %q", doc.Revision, doc.ModifiedAt, doc.SourceURL)
	}
}
