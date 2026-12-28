package confluence

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

// IsSourceWideFailure reports whether a crawl failure means the source may be unusable as a
// whole rather than one page: a rejected credential (401), a rate limit (429 or a 403 naming
// one), or a failure with no HTTP status (a transport error or an unreadable response). Any
// other HTTP error concerns the one page.
func IsSourceWideFailure(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	code, ok := statusCodeFromError(err)
	if !ok {
		return true
	}

	switch code {
	case http.StatusUnauthorized, http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return mentionsRateLimit(err)
	default:
		return false
	}
}

func mentionsRateLimit(err error) bool {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		return strings.Contains(strings.ToLower(apiErr.Body), "rate limit")
	}

	return strings.Contains(strings.ToLower(err.Error()), "rate limit")
}
