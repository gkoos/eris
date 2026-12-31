package jira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testUser  = "ada@example.test"
	testToken = "secret-token"
	testCloud = "11111111-2222-3333-4444-555555555555"
)

// testTransport keeps every retry test quick and predictable.
func testTransport() TransportOptions {
	return TransportOptions{MaxAttempts: 1, InitialBackoff: time.Millisecond, Timeout: 5 * time.Second}
}

func authorised(req *http.Request) bool {
	user, pass, ok := req.BasicAuth()

	return ok && user == testUser && pass == testToken
}

// myselfHandler answers the credential probe, accepting only the test credentials.
func myselfHandler(hits *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		if !authorised(r) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"errorMessages":["Client must be authenticated."]}`))

			return
		}
		_, _ = w.Write([]byte(`{"accountId":"712020:abc","displayName":"Ada Lovelace"}`))
	}
}

func TestResolveAuthClassicUsesTheSite(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/rest/api/3/myself", myselfHandler(nil))
	server := httptest.NewServer(mux)
	defer server.Close()

	clients, err := ResolveAuth(context.Background(), AuthOptions{
		Sites: []string{server.URL}, Username: testUser, Token: testToken, AuthMode: AuthModeClassic, Transport: testTransport(),
	})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	client := clients.ForSite(server.URL)
	if client == nil || client.Mode() != AuthModeClassic || client.APIBaseURL() != server.URL {
		t.Fatalf("client = %v, want classic at the site", client)
	}
}

func TestResolveAuthScopedUsesTheGatewayAndTheCloudID(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ex/jira/"+testCloud+"/rest/api/3/myself", myselfHandler(nil))
	server := httptest.NewServer(mux)
	defer server.Close()

	lookups := 0
	clients, err := resolveAuth(context.Background(), AuthOptions{
		Sites: []string{"https://company.atlassian.net"}, Username: testUser, Token: testToken,
		AuthMode: AuthModeScoped, Transport: testTransport(),
	}, server.URL+"/ex/jira", func(context.Context, string) (string, error) {
		lookups++

		return testCloud, nil
	})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	client := clients.ForSite("https://company.atlassian.net")
	if lookups != 1 || client == nil || client.Mode() != AuthModeScoped {
		t.Fatalf("lookups = %d, client = %v, want one scoped client from one lookup", lookups, client)
	}
	if want := server.URL + "/ex/jira/" + testCloud; client.APIBaseURL() != want {
		t.Fatalf("api base = %q, want %q", client.APIBaseURL(), want)
	}

	// An explicit cloud ID is used as given and needs no lookup.
	overridden, err := resolveAuth(context.Background(), AuthOptions{
		Sites: []string{"https://company.atlassian.net"}, Username: testUser, Token: testToken,
		AuthMode: AuthModeScoped, CloudID: testCloud, Transport: testTransport(),
	}, server.URL+"/ex/jira", func(context.Context, string) (string, error) {
		t.Fatal("the cloud ID lookup must not run when an override is set")

		return "", nil
	})
	if err != nil || overridden.ForSite("https://company.atlassian.net") == nil {
		t.Fatalf("resolve with override = %v, %v", overridden, err)
	}
}

func TestResolveAuthAutoFallsBackOnlyOnAuthRejection(t *testing.T) {
	var gatewayHits atomic.Int32
	mux := http.NewServeMux()
	// The site rejects the credentials; the gateway route accepts them.
	mux.HandleFunc("/rest/api/3/myself", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"errorMessages":["Unauthorized"]}`))
	})
	mux.HandleFunc("/ex/jira/"+testCloud+"/rest/api/3/myself", myselfHandler(&gatewayHits))
	server := httptest.NewServer(mux)
	defer server.Close()

	clients, err := resolveAuth(context.Background(), AuthOptions{
		Sites: []string{server.URL}, Username: testUser, Token: testToken, Transport: testTransport(),
	}, server.URL+"/ex/jira", func(context.Context, string) (string, error) { return testCloud, nil })
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if client := clients.ForSite(server.URL); client == nil || client.Mode() != AuthModeScoped {
		t.Fatalf("client = %v, want the scoped fallback", client)
	}
	if gatewayHits.Load() != 1 {
		t.Fatalf("gateway probe hits = %d, want 1", gatewayHits.Load())
	}
}
