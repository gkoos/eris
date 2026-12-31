// Package jira is the read-only Jira Cloud connector: it authenticates against a Jira site,
// lists the issues a JQL query selects and reads their visible comments. It depends on
// nothing from Eris's internal packages except the shared acquisition error types.
package jira

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// IssueID is Jira's numeric issue id kept as the exact text the API returned, whether it
// came as a JSON string or as a JSON number. It is the identity of an issue document, so it
// is never parsed through a float.
type IssueID string

// UnmarshalJSON accepts a JSON string, a JSON number or null.
func (id *IssueID) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*id = ""
		return nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return fmt.Errorf("issue id: %w", err)
		}
		*id = IssueID(strings.TrimSpace(text))

		return nil
	}

	var number json.Number
	if err := json.Unmarshal(trimmed, &number); err != nil {
		return fmt.Errorf("issue id: expected a string or a number, got %s", trimmed)
	}
	*id = IssueID(number.String())

	return nil
}

// String returns the identifier as the text the index stores.
func (id IssueID) String() string { return string(id) }

// Issue is one issue as the search returned it. Only the fields the connector maps are
// decoded; everything else in the response is ignored.
type Issue struct {
	ID     IssueID     `json:"id"`
	Key    string      `json:"key"`
	Fields IssueFields `json:"fields"`
}

// Named is a Jira object that carries a name and, for projects and status categories, a key.
type Named struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// Status is an issue status with its status category, whose key says whether the issue is
// in progress, done or to do without depending on the site's own status names.
type Status struct {
	Name           string `json:"name"`
	StatusCategory *Named `json:"statusCategory"`
}

// Person is a Jira account as the API returns it. Only the display name is used.
type Person struct {
	DisplayName string `json:"displayName"`
}

// Parent identifies the issue's parent, when the issue has one.
type Parent struct {
	ID  IssueID `json:"id"`
	Key string  `json:"key"`
}

// Attachment is one attachment record. The connector counts them and never downloads them.
type Attachment struct {
	ID       string `json:"id"`
	Filename string `json:"filename"`
}

// Comment is one visible comment of an issue.
type Comment struct {
	ID      string          `json:"id"`
	Author  *Person         `json:"author"`
	Body    json.RawMessage `json:"body"`
	Created string          `json:"created"`
}

// CommentContainer is the paginated comment collection the API returns, either embedded in
// the search response or from the comment endpoint. A nil container means the response
// carried no collection at all, which is not the same as a confirmed zero.
type CommentContainer struct {
	StartAt    int       `json:"startAt"`
	MaxResults int       `json:"maxResults"`
	Total      int       `json:"total"`
	Comments   []Comment `json:"comments"`
}

// IssueFields are the selected standard fields of an issue.
type IssueFields struct {
	Summary        string            `json:"summary"`
	Description    json.RawMessage   `json:"description"`
	Project        *Named            `json:"project"`
	IssueType      *Named            `json:"issuetype"`
	Status         *Status           `json:"status"`
	Priority       *Named            `json:"priority"`
	Resolution     *Named            `json:"resolution"`
	ResolutionDate string            `json:"resolutiondate"`
	Creator        *Person           `json:"creator"`
	Reporter       *Person           `json:"reporter"`
	Assignee       *Person           `json:"assignee"`
	Created        string            `json:"created"`
	Updated        string            `json:"updated"`
	Parent         *Parent           `json:"parent"`
	Labels         []string          `json:"labels"`
	Components     []Named           `json:"components"`
	Attachments    []Attachment      `json:"attachment"`
	Comment        *CommentContainer `json:"comment"`
}
