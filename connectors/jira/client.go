package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// searchFields are the standard fields one search asks for: enough for one document without
// a second, per-issue details request. The embedded comment collection is included; when it
// is not provably complete the comment endpoint is read instead.
var searchFields = []string{
	"summary", "description", "project", "issuetype", "status",
	"priority", "resolution", "resolutiondate", "creator",
	"reporter", "assignee", "created", "updated", "parent",
	"labels", "components", "attachment", "comment",
}

// searchPageSize is how many issues one enhanced search request asks for.
const searchPageSize = 100

// TransportOptions tune the HTTP client one connector client uses.
type TransportOptions struct {
	// MaxAttempts bounds tries for a rate-limited, failed or unreachable request. Zero or
	// below means DefaultMaxAttempts (three attempts: the first and two retries).
	MaxAttempts int
	// InitialBackoff is the delay before the first retry; it doubles per attempt. Zero or
	// below means DefaultInitialBackoff.
	InitialBackoff time.Duration
	// Timeout bounds one whole request. Zero means 90 seconds.
	Timeout time.Duration
}

// Options configure one client, already bound to its API base by the auth resolver.
type Options struct {
	// APIBase is the prefix every request is sent to: the site in classic mode, or the
	// gateway route of the site's cloud ID in scoped mode.
	APIBase string
	// SiteURL is the browser site the documents link to; it is the same site in both modes.
	SiteURL   string
	Mode      string
	Username  string
	Token     string
	Transport TransportOptions
	// HTTPClient replaces the client this package builds. An offline test uses it to trust
	// its own TLS server; production callers leave it nil.
	HTTPClient *http.Client
}

// Client talks to exactly one Jira API base. Basic authentication is sent preemptively and
// only there: a redirect to another host is refused rather than followed with credentials.
type Client struct {
	apiBase  string
	siteURL  string
	mode     string
	username string
	token    string
	http     *http.Client
}

// NewClient builds a client for one API base.
func NewClient(opts Options) *Client {
	httpClient := opts.HTTPClient
	if httpClient == nil {
		timeout := opts.Transport.Timeout
		if timeout <= 0 {
			timeout = 90 * time.Second
		}
		transport := &retryTransport{
			base:           http.DefaultTransport,
			maxAttempts:    opts.Transport.MaxAttempts,
			initialBackoff: opts.Transport.InitialBackoff,
		}
		httpClient = &http.Client{
			Transport:     transport,
			Timeout:       timeout,
			CheckRedirect: sameHostRedirect,
		}
	}

	return &Client{
		apiBase:  strings.TrimSuffix(strings.TrimSpace(opts.APIBase), "/"),
		siteURL:  strings.TrimSuffix(strings.TrimSpace(opts.SiteURL), "/"),
		mode:     opts.Mode,
		username: opts.Username,
		token:    opts.Token,
		http:     httpClient,
	}
}

// APIBaseURL returns the base every request is sent to.
func (c *Client) APIBaseURL() string { return c.apiBase }

// SiteURL returns the browser site the client's documents link to.
func (c *Client) SiteURL() string { return c.siteURL }

// Mode returns the credential style the client was validated with ("classic" or "scoped").
func (c *Client) Mode() string { return c.mode }

// Account is the authenticated user a credential probe returned.
type Account struct {
	AccountID   string `json:"accountId"`
	DisplayName string `json:"displayName"`
}

// Myself calls the current-user endpoint: the read-only credential probe. A Jira search can
// be open to anonymous callers, so a successful search proves nothing about the credentials;
// this call requires them and the Jira user-read scope.
func (c *Client) Myself(ctx context.Context) (Account, error) {
	var account Account
	if err := c.do(ctx, http.MethodGet, "/rest/api/3/myself", nil, &account); err != nil {
		return Account{}, err
	}
	if strings.TrimSpace(account.AccountID) == "" {
		return Account{}, errors.New("jira current-user probe returned no account id")
	}

	return account, nil
}

type searchRequest struct {
	JQL           string   `json:"jql"`
	Fields        []string `json:"fields"`
	MaxResults    int      `json:"maxResults"`
	NextPageToken string   `json:"nextPageToken,omitempty"`
}

type searchResponse struct {
	Issues        []Issue `json:"issues"`
	NextPageToken string  `json:"nextPageToken"`
	IsLast        bool    `json:"isLast"`
}

// Search returns every issue the JQL query selects, following the opaque continuation token
// until Jira reports the final page. A page shorter than the requested size is not the end;
// only the final-page flag is. A nonterminal page without a token, or a repeated token, is
// reported as an error rather than a shorter, silently incomplete listing.
func (c *Client) Search(ctx context.Context, jql string) ([]Issue, error) {
	if strings.TrimSpace(jql) == "" {
		return nil, errors.New("jira search needs a JQL query")
	}

	var issues []Issue
	token := ""
	seen := map[string]bool{}
	for {
		payload, err := json.Marshal(searchRequest{
			JQL: jql, Fields: searchFields, MaxResults: searchPageSize, NextPageToken: token,
		})
		if err != nil {
			return nil, fmt.Errorf("encode jira search request: %w", err)
		}
		var page searchResponse
		if err := c.do(ctx, http.MethodPost, "/rest/api/3/search/jql", payload, &page); err != nil {
			return nil, err
		}
		// A page that carries no issues array is not an empty result: the field is absent
		// from a malformed or truncated answer, and taking it as "no issues" would let the
		// sync treat every previously indexed issue as deleted. An explicit [] is a valid
		// empty selection and decodes to a non-nil slice.
		if page.Issues == nil {
			return nil, errors.New("jira search returned a page without an issues array")
		}
		issues = append(issues, page.Issues...)
		if page.IsLast {
			return issues, nil
		}
		next := strings.TrimSpace(page.NextPageToken)
		if next == "" {
			return nil, errors.New("jira search returned a page that is not the last without a continuation token")
		}
		if next == token || seen[next] {
			return nil, fmt.Errorf("jira search repeated the continuation token %q", next)
		}
		seen[next] = true
		token = next
	}
}
