package confluence

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func attachmentServer(t *testing.T, next func(page string) string) (*httptest.Server, *[]string) {
	t.Helper()

	var cursors []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cursor := r.URL.Query().Get("cursor")
		cursors = append(cursors, cursor)
		id, title := "att1", "one.png"
		if cursor != "" {
			id, title = "att2", "two.png"
		}
		payload := map[string]any{
			"results": []map[string]any{{
				"id": id, "title": title, "mediaType": "image/png", "fileSize": 10, "fileId": "f-" + id, "pageId": "1",
			}},
			"_links": map[string]any{},
		}
		if link := next(cursor); link != "" {
			payload["_links"] = map[string]any{"next": link}
		}
		writeTestJSON(w, http.StatusOK, payload)
	}))
	t.Cleanup(server.Close)

	return server, &cursors
}

func TestGetPageAttachmentsFollowsTheCursor(t *testing.T) {
	server, cursors := attachmentServer(t, func(cursor string) string {
		if cursor == "" {
			return "/wiki/api/v2/pages/1/attachments?cursor=abc&limit=100"
		}

		return ""
	})

	client, err := NewClient(server.URL, server.URL, "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	list, err := client.GetPageAttachments(context.Background(), 1)
	if err != nil {
		t.Fatalf("attachments: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("attachments = %+v, want both pages", list)
	}
	if len(*cursors) != 2 || (*cursors)[1] != "abc" {
		t.Fatalf("cursors = %v, want the cursor taken from the next link", *cursors)
	}
}

func TestGetPageAttachmentsRejectsABadNextLink(t *testing.T) {
	t.Run("no cursor", func(t *testing.T) {
		server, _ := attachmentServer(t, func(string) string { return "/wiki/api/v2/pages/1/attachments?limit=100" })

		client, err := NewClient(server.URL, server.URL, "user", "token",
			RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
		if err != nil {
			t.Fatalf("new client: %v", err)
		}
		if _, err := client.GetPageAttachments(context.Background(), 1); err == nil {
			t.Fatal("want a next link without a cursor rejected")
		}
	})

	t.Run("repeated cursor", func(t *testing.T) {
		server, _ := attachmentServer(t, func(string) string {
			return "/wiki/api/v2/pages/1/attachments?cursor=abc&limit=100"
		})

		client, err := NewClient(server.URL, server.URL, "user", "token",
			RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
		if err != nil {
			t.Fatalf("new client: %v", err)
		}
		if _, err := client.GetPageAttachments(context.Background(), 1); err == nil {
			t.Fatal("want a repeated cursor rejected")
		}
	})
}

func TestAttachmentSignatureDetectsAChangedFileID(t *testing.T) {
	before := []AttachmentData{{ID: "1", FileID: "f1", Filename: "a.png", MediaType: "image/png", FileSizeBytes: 10}}
	after := []AttachmentData{{ID: "1", FileID: "f2", Filename: "a.png", MediaType: "image/png", FileSizeBytes: 10}}

	if ComputeAttachmentSignature(before) == ComputeAttachmentSignature(after) {
		t.Fatal("a changed attachment file ID must change the signature")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDownloadAttachmentRefusesAnHTTPSDowngrade(t *testing.T) {
	client, err := NewClient("https://tenant.atlassian.net", "https://tenant.atlassian.net", "user", "token",
		RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	client.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		header := http.Header{}
		header.Set("Location", "http://tenant.atlassian.net/files/x.bin")

		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    r,
		}, nil
	})

	var buf bytes.Buffer
	err = client.DownloadAttachment(context.Background(), AttachmentData{ID: "att1", PageID: "1"}, 0, &buf)
	if err == nil || !strings.Contains(err.Error(), "https to http") {
		t.Fatalf("err = %v, want the downgrade refused", err)
	}
}
