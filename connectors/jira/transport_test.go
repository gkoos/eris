package jira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// zeroValueClient builds a client the way production does: with no attempt limit and no
// backoff configured, so the transport's documented defaults have to carry the retries.
func zeroValueClient(server *httptest.Server) *Client {
	return NewClient(Options{APIBase: server.URL, SiteURL: server.URL, Mode: AuthModeClassic, Username: testUser, Token: testToken})
}

func TestZeroTransportOptionsRetriesThreeTimes(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Retry-After 0 keeps the default backoff out of the test's running time.
		w.Header().Set("Retry-After", "0")
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusTooManyRequests)

			return
		}
		_, _ = w.Write([]byte(`{"accountId":"712020:abc"}`))
	}))
	defer server.Close()

	if _, err := zeroValueClient(server).Myself(context.Background()); err != nil {
		t.Fatalf("probe: %v, want success on the third attempt", err)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("calls = %d, want 3: the zero value must retry twice", got)
	}
}

func TestZeroTransportOptionsStopsAfterThreeAttempts(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"errorMessages":["rate limited"]}`))
	}))
	defer server.Close()

	_, err := zeroValueClient(server).Myself(context.Background())
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("err = %v, want the rate limit reported once the attempts run out", err)
	}
	if got := calls.Load(); got != DefaultMaxAttempts {
		t.Fatalf("calls = %d, want %d", got, DefaultMaxAttempts)
	}
}
