package indexer

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gkoos/eris/connectors/jira"
)

func TestJiraDocumentRejectsAMalformedADFBody(t *testing.T) {
	malformed := map[string]json.RawMessage{
		"an object without a root type": json.RawMessage(`{"content":[]}`),
		"a document without content":    json.RawMessage(`{"type":"doc"}`),
		"a non-object value":            json.RawMessage(`"just text"`),
		"broken json":                   json.RawMessage(`{"type":`),
	}
	for name, body := range malformed {
		t.Run(name, func(t *testing.T) {
			issue := jira.Issue{ID: "1", Key: "ENG-1", Fields: jira.IssueFields{Summary: "Broken", Description: body}}
			if _, err := jiraDocument(jiraSource(), issue, nil, DefaultChunkSize, DefaultChunkOverlap); err == nil {
				t.Fatal("a body that is not an ADF document must fail the issue")
			}
		})
	}

	// An absent or null description and a valid empty document are all acceptable.
	accepted := map[string]json.RawMessage{
		"absent": nil,
		"null":   json.RawMessage(`null`),
		"empty":  json.RawMessage(`{"type":"doc","version":1,"content":[]}`),
	}
	for name, body := range accepted {
		t.Run(name, func(t *testing.T) {
			issue := jira.Issue{ID: "1", Key: "ENG-1", Fields: jira.IssueFields{Summary: "Fine", Description: body}}
			if _, err := jiraDocument(jiraSource(), issue, nil, DefaultChunkSize, DefaultChunkOverlap); err != nil {
				t.Fatalf("err = %v, want an absent or empty body accepted", err)
			}
		})
	}
}

func TestJiraSourceWideErrorSeparatesTheTwoScopes(t *testing.T) {
	sourceWide := map[string]error{
		"unauthorised": &jira.APIError{StatusCode: http.StatusUnauthorized},
		"forbidden":    &jira.APIError{StatusCode: http.StatusForbidden},
		"rate limited": &jira.APIError{StatusCode: http.StatusTooManyRequests},
		"server error": &jira.APIError{StatusCode: http.StatusBadGateway},
		"cancelled":    context.Canceled,
	}
	for name, err := range sourceWide {
		if !jiraSourceWideError(err) {
			t.Fatalf("%s must abort the source", name)
		}
	}
	perIssue := map[string]error{
		"not found":     &jira.APIError{StatusCode: http.StatusNotFound},
		"bad request":   &jira.APIError{StatusCode: http.StatusBadRequest},
		"broken answer": &json.SyntaxError{},
		"nil":           nil,
	}
	for name, err := range perIssue {
		if jiraSourceWideError(err) {
			t.Fatalf("%s must be the issue's own failure", name)
		}
	}
}
