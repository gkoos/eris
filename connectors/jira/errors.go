package jira

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// APIError is a non-2xx answer from the Jira API. Messages are Jira's own errorMessages and
// errors entries, bounded so an error string never grows without limit. No credential ever
// reaches it: authentication travels in a header, not in the URL.
type APIError struct {
	StatusCode int
	Method     string
	URL        string
	Messages   []string
	Detail     string
}

func (e *APIError) Error() string {
	message := fmt.Sprintf("jira %s %s returned status %d", e.Method, e.URL, e.StatusCode)
	if len(e.Messages) > 0 {
		message += ": " + strings.Join(e.Messages, "; ")
	}
	if e.Detail != "" {
		message += ": " + e.Detail
	}

	return message
}

// IsAuthFailure reports whether Jira rejected the credentials or the token lacks a scope
// this call needs. Auto mode falls back from classic to scoped only on this, never on a
// rate limit, a server error, a network failure or an invalid query.
func IsAuthFailure(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden
	}

	return false
}
