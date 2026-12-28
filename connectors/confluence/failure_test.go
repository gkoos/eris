package confluence

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestIsSourceWideFailureClassifiesFailures(t *testing.T) {
	plain := errors.New("dial tcp 127.0.0.1:443: connect: connection refused")
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"transport error", plain, true},
		{"wrapped transport error", fmt.Errorf("fetch: %w", plain), true},
		{"cancelled", context.Canceled, true},
		{"deadline", context.DeadlineExceeded, true},
		{"401", &apiError{Status: http.StatusUnauthorized}, true},
		{"429", &apiError{Status: http.StatusTooManyRequests}, true},
		{"403 rate limit body", &apiError{Status: http.StatusForbidden, Body: `{"message":"You have exceeded a secondary rate limit"}`}, true},
		{"403 plain", &apiError{Status: http.StatusForbidden, Body: `{"message":"Forbidden"}`}, false},
		{"403 status error naming rate limit", &httpStatusError{statusCode: http.StatusForbidden, err: errors.New("Rate limit exceeded")}, true},
		{"403 status error plain", &httpStatusError{statusCode: http.StatusForbidden, err: errors.New("no permission")}, false},
		{"404", &apiError{Status: http.StatusNotFound}, false},
		{"500", &apiError{Status: http.StatusInternalServerError}, false},
		{"wrapped 500", fmt.Errorf("failed to fetch page 1 (status 500): %w", &httpStatusError{statusCode: http.StatusInternalServerError, err: errors.New("server error")}), false},
		{"wrapped 401", fmt.Errorf("failed to fetch page 1 (status 401): %w", &httpStatusError{statusCode: http.StatusUnauthorized, err: errors.New("unauthorized")}), true},
	}
	for _, c := range cases {
		if got := IsSourceWideFailure(c.err); got != c.want {
			t.Errorf("%s: IsSourceWideFailure(%v) = %v, want %v", c.name, c.err, got, c.want)
		}
	}
}
