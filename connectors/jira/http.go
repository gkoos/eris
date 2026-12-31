package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

// do sends one request to the client's API base. A 2xx answer is decoded into out when one is
// given; anything else becomes an *APIError carrying Jira's own messages.
func (c *Client) do(ctx context.Context, method, path string, payload []byte, out any) error {
	var body io.Reader
	if payload != nil {
		// A *bytes.Reader gives http.NewRequestWithContext a GetBody, which is what lets the
		// retry transport replay the identical request.
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.apiBase+path, body)
	if err != nil {
		return fmt.Errorf("build jira request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.SetBasicAuth(c.username, c.token)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("jira %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return apiError(resp, method, path)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))

		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode jira %s %s response: %w", method, path, err)
	}

	return nil
}

// apiError turns a non-2xx answer into an *APIError, keeping Jira's errorMessages and field
// errors when the body carries them and a bounded snippet of the body otherwise.
func apiError(resp *http.Response, method, path string) error {
	const limit = 2048
	data, _ := io.ReadAll(io.LimitReader(resp.Body, limit))

	apiErr := &APIError{StatusCode: resp.StatusCode, Method: method, URL: path}
	var decoded struct {
		ErrorMessages []string          `json:"errorMessages"`
		Errors        map[string]string `json:"errors"`
	}
	if json.Unmarshal(data, &decoded) == nil {
		apiErr.Messages = append(apiErr.Messages, decoded.ErrorMessages...)
		keys := make([]string, 0, len(decoded.Errors))
		for key := range decoded.Errors {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			apiErr.Messages = append(apiErr.Messages, key+": "+decoded.Errors[key])
		}
	}
	if len(apiErr.Messages) == 0 {
		detail := strings.TrimSpace(string(data))
		if runes := []rune(detail); len(runes) > 200 {
			detail = string(runes[:200]) + "…"
		}
		apiErr.Detail = detail
	}

	return apiErr
}

// sameHostRedirect refuses to follow a redirect to another host, so credentials cannot be
// carried off the Jira API base, and bounds redirect chains.
func sameHostRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("stopped after 5 redirects")
	}
	if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
		return fmt.Errorf("jira refused a redirect from %s to %s", via[0].URL.Host, req.URL.Host)
	}

	return nil
}
