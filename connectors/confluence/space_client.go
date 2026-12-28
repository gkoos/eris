package confluence

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// spaceKeyEntry is one in-flight or completed lookup: callers for the same space wait on done
// instead of sending another request.
type spaceKeyEntry struct {
	done chan struct{}
	key  string
	err  error
}

// spaceKeyCache remembers resolved space keys for one client and merges concurrent lookups of
// the same space into one request.
type spaceKeyCache struct {
	mu      sync.Mutex
	entries map[string]*spaceKeyEntry
}

// GetSpaceKey resolves the key of a space from its numeric id through the v2 spaces API. A
// resolved key is cached; a failed or empty answer is returned as an error and not cached, so a
// later call tries again.
func (c *Client) GetSpaceKey(ctx context.Context, spaceID string) (string, error) {
	spaceID = strings.TrimSpace(spaceID)
	if spaceID == "" {
		return "", nil
	}

	c.spaceKeys.mu.Lock()
	if entry, ok := c.spaceKeys.entries[spaceID]; ok {
		c.spaceKeys.mu.Unlock()
		select {
		case <-entry.done:
			return entry.key, entry.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	entry := &spaceKeyEntry{done: make(chan struct{})}
	c.spaceKeys.entries[spaceID] = entry
	c.spaceKeys.mu.Unlock()

	entry.key, entry.err = c.fetchSpaceKey(ctx, spaceID)

	c.spaceKeys.mu.Lock()
	if entry.err != nil {
		delete(c.spaceKeys.entries, spaceID)
	}
	c.spaceKeys.mu.Unlock()
	close(entry.done)

	return entry.key, entry.err
}

func (c *Client) fetchSpaceKey(ctx context.Context, spaceID string) (string, error) {
	endpoint := fmt.Sprintf("%s/wiki/api/v2/spaces/%s", c.apiBaseURL, url.PathEscape(spaceID))
	req, err := c.newAuthedRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("build space request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	var payload struct {
		Key string `json:"key"`
	}
	if err := c.doJSONRequest(req, &payload); err != nil {
		return "", fmt.Errorf("fetch space %s: %w", spaceID, err)
	}
	key := strings.TrimSpace(payload.Key)
	if key == "" {
		return "", fmt.Errorf("fetch space %s: the response named no key", spaceID)
	}

	return key, nil
}
