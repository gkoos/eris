package jira

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// maxRetryAfter caps how long a Retry-After header can hold a request back, so a hostile or
// misconfigured answer cannot stall a run indefinitely.
const maxRetryAfter = 30 * time.Second

// DefaultMaxAttempts is how many tries one request gets when the caller sets no attempt
// limit: the first attempt and two retries. TransportOptions.MaxAttempts documents the same
// default, and the zero value must behave that way.
const DefaultMaxAttempts = 3

// DefaultInitialBackoff is the delay before the first retry when none is configured; it
// doubles per attempt up to maxRetryAfter.
const DefaultInitialBackoff = 500 * time.Millisecond

// retryTransport retries a request on a rate limit, a server error or a network failure.
// The request is replayed through GetBody, which is how the search POST keeps the identical
// JQL, field list and continuation token on every attempt. A request whose body cannot be
// replayed is never retried; a cancelled or expired context ends the retries at once.
type retryTransport struct {
	base           http.RoundTripper
	maxAttempts    int
	initialBackoff time.Duration
}

func (t *retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, errors.New("jira retry transport: nil request")
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	attempts := t.maxAttempts
	if attempts < 1 {
		attempts = DefaultMaxAttempts
	}

	for attempt := 1; ; attempt++ {
		attemptReq, err := cloneRequest(req)
		if err != nil {
			return nil, err
		}
		resp, err := base.RoundTrip(attemptReq)
		if attempt == attempts || !retryable(req, resp, err) {
			return resp, err
		}

		wait := t.backoff(attempt, resp)
		if resp != nil && resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
			_ = resp.Body.Close()
		}
		if err := sleepContext(req.Context(), wait); err != nil {
			return nil, err
		}
	}
}

// cloneRequest copies the request for one attempt, taking a fresh body from GetBody so a
// retried POST carries the same payload.
func cloneRequest(req *http.Request) (*http.Request, error) {
	cloned := req.Clone(req.Context())
	if req.Body == nil {
		return cloned, nil
	}
	if req.GetBody == nil {
		return nil, errors.New("jira request body cannot be replayed for a retry")
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	cloned.Body = body

	return cloned, nil
}

// retryable decides whether another attempt can change the outcome: a rate limit, a server
// error or a transport failure does, a cancelled context or a normal answer does not.
func retryable(req *http.Request, resp *http.Response, err error) bool {
	if req.Body != nil && req.GetBody == nil {
		return false
	}
	if req.Context().Err() != nil {
		return false
	}
	if err != nil {
		return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
	}
	if resp == nil {
		return false
	}

	return resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
}

// backoff is how long to wait before the next attempt: the answer's Retry-After when it
// carries one, otherwise an exponential step from the configured initial delay.
func (t *retryTransport) backoff(attempt int, resp *http.Response) time.Duration {
	if resp != nil {
		if raw := strings.TrimSpace(resp.Header.Get("Retry-After")); raw != "" {
			if seconds, err := strconv.Atoi(raw); err == nil && seconds >= 0 {
				if wait := time.Duration(seconds) * time.Second; wait < maxRetryAfter {
					return wait
				}

				return maxRetryAfter
			}
		}
	}

	initial := t.initialBackoff
	if initial <= 0 {
		initial = DefaultInitialBackoff
	}
	if wait := initial << (attempt - 1); wait < maxRetryAfter {
		return wait
	}

	return maxRetryAfter
}

// sleepContext waits for d unless the context ends first, so cancelling a run stops a retry
// wait immediately.
func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
