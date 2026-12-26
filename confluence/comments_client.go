package confluence

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// GetPageComments fetches comments and looks up author display names.
func (c *Client) GetPageComments(ctx context.Context, pageID int64) ([]CommentData, error) {
	rootEndpoint := fmt.Sprintf("%s/wiki/api/v2/pages/%d/footer-comments?limit=100&body-format=atlas_doc_format", c.apiBaseURL, pageID)

	comments, err := c.fetchV2CommentsFromEndpoint(ctx, rootEndpoint, true)
	if err != nil {
		return nil, err
	}

	// Fetch nested replies recursively via /footer-comments/{id}/children.
	queue := make([]string, 0, len(comments))
	visited := make(map[string]bool)
	for _, comment := range comments {
		if id := strings.TrimSpace(comment.ID); id != "" {
			queue = append(queue, id)
		}
	}

	for len(queue) > 0 {
		commentID := queue[0]
		queue = queue[1:]

		if commentID == "" || visited[commentID] {
			continue
		}
		visited[commentID] = true

		childrenEndpoint := fmt.Sprintf("%s/wiki/api/v2/footer-comments/%s/children?limit=100&body-format=atlas_doc_format", c.apiBaseURL, url.PathEscape(commentID))
		children, err := c.fetchV2CommentsFromEndpoint(ctx, childrenEndpoint, false)
		if err != nil {
			return nil, err
		}

		for _, child := range children {
			comments = append(comments, child)
			if childID := strings.TrimSpace(child.ID); childID != "" {
				queue = append(queue, childID)
			}
		}
	}

	// Populate author display names using cached lookups.
	for i := range comments {
		if comments[i].AuthorID != "" {
			comments[i].Author = c.GetUserDisplayName(ctx, comments[i].AuthorID)
			// If GetUserDisplayName returns empty, keep the authorID as fallback
			if comments[i].Author == "" {
				comments[i].Author = comments[i].AuthorID
			}
		}
	}

	return comments, nil
}

// fetchV2CommentsFromEndpoint reads one comment listing. A 404 is only an empty list for
// the first request of the root listing when allowNotFound is set.
func (c *Client) fetchV2CommentsFromEndpoint(ctx context.Context, endpoint string, allowNotFound bool) ([]CommentData, error) {
	comments := make([]CommentData, 0)
	first := true
	visited := map[string]bool{endpoint: true}

	for {
		// endpoint starts as a URL built from c.apiBaseURL, but subsequent
		// iterations may reassign it to an API-provided _links.next value,
		// which could point cross-host. Only attach credentials when the
		// endpoint still targets the Confluence host.
		req, err := c.newConditionallyAuthedRequest(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, fmt.Errorf("build v2 comments request: %w", err)
		}

		var payload struct {
			Results []struct {
				ID              string `json:"id"`
				ParentCommentID string `json:"parentCommentId"`
				Version         struct {
					CreatedAt string `json:"createdAt"`
					AuthorID  string `json:"authorId"`
				} `json:"version"`
				Body struct {
					AtlasDocFormat struct {
						Value string `json:"value"`
					} `json:"atlas_doc_format"`
				} `json:"body"`
			} `json:"results"`
			Links struct {
				Next string `json:"next"`
			} `json:"_links"`
		}

		if err := c.doJSONRequest(req, &payload); err != nil {
			var apiErr *apiError
			if allowNotFound && first && errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
				return comments, nil
			}
			return nil, fmt.Errorf("request v2 comments: %w", err)
		}
		first = false

		for _, item := range payload.Results {
			authorID := strings.TrimSpace(item.Version.AuthorID)

			created := parseConfluenceTime(item.Version.CreatedAt)
			comments = append(comments, CommentData{
				ID:        strings.TrimSpace(item.ID),
				ParentID:  strings.TrimSpace(item.ParentCommentID),
				AuthorID:  authorID,
				Author:    "", // Will be populated by GetUserDisplayName later
				CreatedAt: created,
				UpdatedAt: created,
				Body:      strings.TrimSpace(item.Body.AtlasDocFormat.Value),
			})
		}

		next := resolveNextEndpoint(c.apiBaseURL, payload.Links.Next)
		if strings.TrimSpace(payload.Links.Next) == "" {
			break
		}
		if next == "" {
			return nil, fmt.Errorf("request v2 comments: invalid pagination link %q", payload.Links.Next)
		}
		if visited[next] {
			return nil, fmt.Errorf("request v2 comments: pagination repeats %s", next)
		}
		visited[next] = true
		endpoint = next
	}

	return comments, nil
}
