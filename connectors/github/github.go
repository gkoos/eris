// Package github acquires the files of a repository at one commit through the GitHub REST
// API, with no clone and no git executable. Resolve turns a branch into a commit, Tree lists
// that commit's files with their blob ids, and Open reads a blob. A failure that stops the
// source is an *acquire.SourceError; one confined to a blob is an *acquire.ItemError.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gkoos/eris/connectors/acquire"
)

// DefaultAPIBase is the GitHub REST API unless Options.APIBase names another host.
const DefaultAPIBase = "https://api.github.com"

const (
	acceptJSON   = "application/vnd.github+json"
	acceptRaw    = "application/vnd.github.raw+json"
	apiVersion   = "2022-11-28"
	userAgent    = "eris-connectors"
	defaultRetry = 2
	// defaultRetryDelay doubles on each attempt.
	defaultRetryDelay = 250 * time.Millisecond
	// defaultMaxRetryWait is the longest one retry may wait.
	defaultMaxRetryWait = 5 * time.Second
	defaultTimeout      = 60 * time.Second
	// maxErrorBody is how much of a failed response is read for its message.
	maxErrorBody = 512
)

// maxJSONBody bounds a decoded response. A variable so tests can lower it.
var maxJSONBody = 32 << 20

// secondaryLimitWait is the wait GitHub asks for after a secondary rate limit that arrives
// without Retry-After. A variable so tests can lower it.
var secondaryLimitWait = time.Minute

// Options configures a Client.
type Options struct {
	// Token authenticates the requests. It is optional for public repositories and never
	// appears in an error.
	Token string
	// APIBase overrides DefaultAPIBase.
	APIBase string
	// HTTPClient sends the requests. Nil uses a client with a timeout.
	HTTPClient *http.Client
	// MaxRetries is how many times a failed request is tried again. Zero uses two, a negative
	// value disables retries.
	MaxRetries int
	// RetryDelay is the first backoff between attempts. Zero uses 250 milliseconds.
	RetryDelay time.Duration
	// MaxRetryWait is the longest one retry may wait. Zero uses five seconds.
	MaxRetryWait time.Duration
}

// Client reads repositories through the GitHub REST API. It is safe for concurrent use.
type Client struct {
	apiBase    string
	token      string
	http       *http.Client
	retries    int
	retryDelay time.Duration
	maxWait    time.Duration
}

// New builds a Client from the options.
func New(opts Options) *Client {
	apiBase := strings.TrimRight(strings.TrimSpace(opts.APIBase), "/")
	if apiBase == "" {
		apiBase = DefaultAPIBase
	}

	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultTimeout}
	}

	retries := opts.MaxRetries
	switch {
	case retries == 0:
		retries = defaultRetry
	case retries < 0:
		retries = 0
	}

	retryDelay := opts.RetryDelay
	if retryDelay <= 0 {
		retryDelay = defaultRetryDelay
	}

	maxWait := opts.MaxRetryWait
	if maxWait <= 0 {
		maxWait = defaultMaxRetryWait
	}

	return &Client{
		apiBase:    apiBase,
		token:      strings.TrimSpace(opts.Token),
		http:       httpClient,
		retries:    retries,
		retryDelay: retryDelay,
		maxWait:    maxWait,
	}
}

// Resolve returns the commit a branch points at.
func (c *Client) Resolve(ctx context.Context, repo string, branch string) (string, error) {
	target := ref(repo, branch)
	if err := checkRepo(repo); err != nil {
		return "", c.sourceFailure(target, err)
	}

	// Accept the ref form, refs/heads/x, as well as the bare branch name.
	branch = strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/")
	if branch == "" {
		return "", c.sourceFailure(target, errors.New("branch is empty"))
	}

	var payload struct {
		Object struct {
			SHA  string `json:"sha"`
			Type string `json:"type"`
		} `json:"object"`
	}
	if err := c.getJSON(ctx, refPath(repo, branch), sourceRequest, target, &payload); err != nil {
		return "", err
	}
	if strings.TrimSpace(payload.Object.SHA) == "" {
		return "", c.sourceFailure(target, errors.New("the branch resolved to no commit"))
	}

	return payload.Object.SHA, nil
}

// Commit returns the commit a full SHA names, so a source pinned to one fails at once when
// the commit does not exist. The SHA is checked before any request is made.
func (c *Client) Commit(ctx context.Context, repo string, sha string) (string, error) {
	target := ref(repo, sha)
	if err := checkRepo(repo); err != nil {
		return "", c.sourceFailure(target, err)
	}
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !commitPattern.MatchString(sha) {
		return "", c.sourceFailure(target, errors.New("commit must be a full 40-character SHA"))
	}

	var payload struct {
		SHA string `json:"sha"`
	}
	if err := c.getJSON(ctx, commitPath(repo, sha), sourceRequest, target, &payload); err != nil {
		return "", err
	}
	// A proxy or another host must not be able to swap the commit the pin names.
	if !strings.EqualFold(strings.TrimSpace(payload.SHA), sha) {
		return "", c.sourceFailure(target, errors.New("resolved commit does not match requested SHA"))
	}

	return sha, nil
}

// ResponseError is a failed GitHub response, with the token redacted out of its message.
type ResponseError struct {
	Status  int
	Message string
}

func (e *ResponseError) Error() string {
	status := fmt.Sprintf("%d %s", e.Status, http.StatusText(e.Status))
	if strings.TrimSpace(e.Message) == "" {
		return "github responded " + status
	}

	return fmt.Sprintf("github responded %s: %s", status, e.Message)
}

// requestKind says whether a failed request stops the source or only one item. A transport
// failure always stops the source.
type requestKind int

const (
	sourceRequest requestKind = iota
	itemRequest
)

// get sends one GET request, retrying a rate limit, a server error, a transport failure or a
// refusal whose body broke mid-read while the retry budget and MaxRetryWait allow it.
func (c *Client) get(ctx context.Context, path string, accept string, kind requestKind, target string) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, c.sourceFailure(target, err)
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiBase+"/"+path, nil)
		if err != nil {
			return nil, c.sourceFailure(target, err)
		}
		req.Header.Set("Accept", accept)
		req.Header.Set("X-GitHub-Api-Version", apiVersion)
		req.Header.Set("User-Agent", userAgent)
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}

		resp, err := c.http.Do(req)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, c.sourceFailure(target, ctxErr)
			}
			failure := c.sourceFailure(target, err)
			if attempt >= c.retries {
				return nil, failure
			}
			if err := sleep(ctx, c.backoff(attempt)); err != nil {
				return nil, c.sourceFailure(target, err)
			}
			continue
		}

		if resp.StatusCode == http.StatusOK {
			return resp, nil
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody+1))
		_ = resp.Body.Close()
		if readErr != nil {
			// The refusal broke mid-read: its bytes are not echoed and a transport failure
			// stops the source.
			failure := c.sourceFailure(target, fmt.Errorf("read the refusal: %w", readErr))
			if attempt >= c.retries {
				return nil, failure
			}
			if err := sleep(ctx, c.backoff(attempt)); err != nil {
				return nil, c.sourceFailure(target, err)
			}
			continue
		}
		// A body that did not fit is not echoed: a token cut at the limit cannot be redacted.
		truncated := int64(len(body)) > maxErrorBody
		if truncated {
			body = body[:maxErrorBody]
		}
		failure := c.failureFor(resp, body, truncated, kind, target)

		delay, retry := c.retryWait(resp, body, attempt)
		if !retry || attempt >= c.retries {
			return nil, failure
		}
		if err := sleep(ctx, delay); err != nil {
			return nil, c.sourceFailure(target, err)
		}
	}
}

// getJSON sends one GET request and decodes the whole body.
func (c *Client) getJSON(ctx context.Context, path string, kind requestKind, target string, out any) error {
	resp, err := c.get(ctx, path, acceptJSON, kind, target)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxJSONBody)+1))
	switch {
	case err != nil:
		return c.jsonFailure(kind, target, fmt.Errorf("read the response: %w", err))
	case len(data) > maxJSONBody:
		return c.jsonFailure(kind, target, fmt.Errorf("the response body was longer than %d bytes", maxJSONBody))
	}
	if err := json.Unmarshal(data, out); err != nil {
		return c.jsonFailure(kind, target, fmt.Errorf("decode the response: %w", err))
	}

	return nil
}

// jsonFailure scopes a failed response body to the source or to one item.
func (c *Client) jsonFailure(kind requestKind, target string, cause error) error {
	if kind == itemRequest {
		return c.itemFailure(target, cause)
	}

	return c.sourceFailure(target, cause)
}

// failureFor scopes a failed response to the source or to one item, with the token redacted.
func (c *Client) failureFor(resp *http.Response, body []byte, truncated bool, kind requestKind, target string) error {
	cause := &ResponseError{Status: resp.StatusCode, Message: c.redact(errorMessage(body, truncated))}
	if kind == itemRequest && !isSourceWide(resp, body) {
		return c.itemFailure(target, cause)
	}

	return c.sourceFailure(target, cause)
}

// isSourceWide reports whether a failed response concerns the whole source: a 401, or a rate
// limit however it was reported.
func isSourceWide(resp *http.Response, body []byte) bool {
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return true
	case http.StatusForbidden, http.StatusTooManyRequests:
		return isRateLimited(resp, body)
	default:
		return false
	}
}

// responseMessage is the message the API sent, or the start of the body.
func responseMessage(body []byte) string {
	var payload struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &payload); err == nil && strings.TrimSpace(payload.Message) != "" {
		return strings.TrimSpace(payload.Message)
	}

	return strings.TrimSpace(string(body))
}

// errorMessage is the API's message, or a note that the body was too long to echo.
func errorMessage(body []byte, truncated bool) string {
	if truncated {
		return fmt.Sprintf("the response body was longer than %d bytes", maxErrorBody)
	}

	return responseMessage(body)
}

// redact hides the token in text that came from the API or the transport.
func (c *Client) redact(text string) string {
	if c.token == "" || !strings.Contains(text, c.token) {
		return text
	}

	return strings.ReplaceAll(text, c.token, "***")
}

// redactErrf redacts the token out of an error, keeping the error when it carries none.
func (c *Client) redactErrf(err error) error {
	if err == nil || c.redact(err.Error()) == err.Error() {
		return err
	}

	return errors.New(c.redact(err.Error()))
}

// sourceFailure wraps a cause as a failure of the whole source, redacting the token out of the
// reference and the cause.
func (c *Client) sourceFailure(target string, cause error) *acquire.SourceError {
	return &acquire.SourceError{Root: c.redact(target), Err: c.redactErrf(cause)}
}

// itemFailure wraps a cause as the failure of one item, redacting the same way.
func (c *Client) itemFailure(key string, cause error) *acquire.ItemError {
	return &acquire.ItemError{Key: c.redact(key), Err: c.redactErrf(cause)}
}

// retryWait returns how long to wait before another attempt, if the response is worth one. A
// wait longer than MaxRetryWait is not taken.
func (c *Client) retryWait(resp *http.Response, body []byte, attempt int) (time.Duration, bool) {
	limited := false
	switch {
	case resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode == http.StatusForbidden:
		if !isRateLimited(resp, body) {
			return 0, false
		}
		limited = true
	case resp.StatusCode >= http.StatusInternalServerError, resp.StatusCode == http.StatusRequestTimeout:
	default:
		return 0, false
	}

	delay := c.backoff(attempt)
	if hinted, ok := retryAfter(resp); ok {
		delay = hinted
	} else if limited {
		if quotaSpent(resp) {
			if reset, ok := rateLimitReset(resp); ok {
				delay = max(reset, 0)
			} else {
				delay = secondaryLimitWait
			}
		} else {
			// A secondary limit asks for at least a minute.
			delay = max(delay, secondaryLimitWait)
		}
	}
	if delay > c.maxWait {
		return 0, false
	}

	return delay, true
}

// backoff doubles the first delay per attempt, up to MaxRetryWait.
func (c *Client) backoff(attempt int) time.Duration {
	delay := c.retryDelay
	for range attempt {
		if delay >= c.maxWait {
			return c.maxWait
		}
		delay *= 2
	}

	return min(delay, c.maxWait)
}

// isRateLimited reports whether the response says a limit was reached. A 403 can say so only
// in its message, with the quota still showing requests left.
func isRateLimited(resp *http.Response, body []byte) bool {
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
	default:
		return false
	}

	return quotaSpent(resp) || strings.TrimSpace(resp.Header.Get("Retry-After")) != "" || mentionsRateLimit(body)
}

// quotaSpent reports whether the response says the request quota is exhausted.
func quotaSpent(resp *http.Response) bool {
	return strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining")) == "0"
}

// mentionsRateLimit reports whether a refusal names a rate limit as its cause.
func mentionsRateLimit(body []byte) bool {
	return strings.Contains(strings.ToLower(responseMessage(body)), "rate limit")
}

// retryAfter reads the wait the API asked for, in seconds.
func retryAfter(resp *http.Response) (time.Duration, bool) {
	value := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if value == "" {
		return 0, false
	}
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds < 0 {
		return 0, false
	}

	return time.Duration(seconds) * time.Second, true
}

// rateLimitReset reads how long until the current rate limit window resets.
func rateLimitReset(resp *http.Response) (time.Duration, bool) {
	value := strings.TrimSpace(resp.Header.Get("X-RateLimit-Reset"))
	if value == "" {
		return 0, false
	}
	epoch, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, false
	}

	return time.Until(time.Unix(epoch, 0)), true
}

// sleep waits for delay, or returns the context's error when the run is cancelled first.
func sleep(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// repoSegmentPattern keeps an owner and a repository name to what a GitHub path can hold.
var repoSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// commitPattern accepts a full commit SHA-1, upper or lower case.
var commitPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// checkRepo refuses a repository that is not written "owner/name".
func checkRepo(repo string) error {
	owner, name, found := strings.Cut(strings.TrimSpace(repo), "/")
	if !found || strings.Contains(name, "/") || !repoSegmentPattern.MatchString(owner) || !repoSegmentPattern.MatchString(name) {
		return fmt.Errorf("repository %q must be written owner/name", repo)
	}

	return nil
}

// repoPath escapes a repository for use in a request path.
func repoPath(repo string) string {
	owner, name, _ := strings.Cut(strings.TrimSpace(repo), "/")

	return url.PathEscape(owner) + "/" + url.PathEscape(name)
}

// refPath is the ref endpoint of a branch, each segment escaped.
func refPath(repo string, branch string) string {
	segments := strings.Split(branch, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}

	return "repos/" + repoPath(repo) + "/git/ref/heads/" + strings.Join(segments, "/")
}

// treePath is the tree endpoint of a tree or commit id.
func treePath(repo string, sha string) string {
	return "repos/" + repoPath(repo) + "/git/trees/" + url.PathEscape(sha)
}

// commitPath is the commit endpoint of a commit id.
func commitPath(repo string, sha string) string {
	return "repos/" + repoPath(repo) + "/git/commits/" + url.PathEscape(sha)
}

// blobPath is the blob endpoint of a blob id.
func blobPath(repo string, sha string) string {
	return "repos/" + repoPath(repo) + "/git/blobs/" + url.PathEscape(sha)
}

// ref names a repository at a revision for an error, so a message says which source failed.
func ref(repo string, revision string) string {
	return strings.TrimSpace(repo) + "@" + strings.TrimSpace(revision)
}
