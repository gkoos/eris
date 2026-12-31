package jira

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// commentPageSize is how many comments one comment request asks for.
const commentPageSize = 100

// Comments returns an issue's complete visible comment list. The collection the search
// carried is used when it is provably complete: it starts at zero and accounts for the
// reported total, and a reported total of zero with no comments is a confirmed empty list.
// Absent or partial collection information is not confirmation of anything, so the whole
// list is read from the comment endpoint and the embedded prefix is not appended to it.
func (c *Client) Comments(ctx context.Context, issue Issue) ([]Comment, error) {
	if container := issue.Fields.Comment; container != nil {
		if container.Total == 0 && len(container.Comments) == 0 {
			return nil, nil
		}
		if container.StartAt == 0 && container.Total > 0 && len(container.Comments) >= container.Total {
			return orderComments(container.Comments), nil
		}
	}

	return c.commentsFromEndpoint(ctx, issue.ID.String())
}

// commentsFromEndpoint reads the comment collection page by page until the reported total is
// reached. An empty page before the total, or a page that reports no total while returning
// comments, is an error rather than a shorter list.
func (c *Client) commentsFromEndpoint(ctx context.Context, issueID string) ([]Comment, error) {
	if strings.TrimSpace(issueID) == "" {
		return nil, errors.New("jira issue id is empty, so its comments cannot be read")
	}

	var all []Comment
	startAt := 0
	for {
		path := fmt.Sprintf("/rest/api/3/issue/%s/comment?startAt=%d&maxResults=%d",
			url.PathEscape(issueID), startAt, commentPageSize)
		var page CommentContainer
		if err := c.do(ctx, http.MethodGet, path, nil, &page); err != nil {
			return nil, err
		}
		if len(page.Comments) == 0 {
			if page.Total <= startAt {
				break
			}

			return nil, fmt.Errorf("jira comments for issue %s returned an empty page at %d of %d", issueID, startAt, page.Total)
		}
		if page.Total <= 0 {
			return nil, fmt.Errorf("jira comments for issue %s reported total %d while returning comments", issueID, page.Total)
		}
		all = append(all, page.Comments...)
		startAt += len(page.Comments)
		if startAt >= page.Total {
			break
		}
	}

	return orderComments(all), nil
}

// orderComments removes duplicate comments by id and sorts the rest by creation time, with
// the comment id breaking a tie, so the rendered document is the same on every sync.
func orderComments(comments []Comment) []Comment {
	seen := make(map[string]bool, len(comments))
	unique := make([]Comment, 0, len(comments))
	for _, comment := range comments {
		if comment.ID != "" {
			if seen[comment.ID] {
				continue
			}
			seen[comment.ID] = true
		}
		unique = append(unique, comment)
	}

	sort.SliceStable(unique, func(i, j int) bool {
		left, leftOK := Timestamp(unique[i].Created)
		right, rightOK := Timestamp(unique[j].Created)
		if leftOK && rightOK && left != right {
			return left < right
		}
		if unique[i].Created != unique[j].Created {
			return unique[i].Created < unique[j].Created
		}

		return unique[i].ID < unique[j].ID
	})

	return unique
}
