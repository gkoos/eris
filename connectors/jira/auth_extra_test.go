package jira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestResolveAuthAutoDoesNotFallBackOnAServerError(t *testing.T) {
	var gatewayHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/rest/api/3/myself", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	mux.HandleFunc("/ex/jira/"+testCloud+"/rest/api/3/myself", myselfHandler(&gatewayHits))
	server := httptest.NewServer(mux)
	defer server.Close()

	_, err := resolveAuth(context.Background(), AuthOptions{
		Sites: []string{server.URL}, Username: testUser, Token: testToken, Transport: testTransport(),
	}, server.URL+"/ex/jira", func(context.Context, string) (string, error) { return testCloud, nil })
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("err = %v, want the server error reported", err)
	}
	if gatewayHits.Load() != 0 {
		t.Fatalf("gateway probe hits = %d, want none: auto falls back on an auth rejection only", gatewayHits.Load())
	}
}

func TestResolveAuthRefusesOneCloudIDForSeveralSites(t *testing.T) {
	_, err := resolveAuth(context.Background(), AuthOptions{
		Sites:    []string{"https://one.atlassian.net", "https://two.atlassian.net"},
		Username: testUser, Token: testToken, AuthMode: AuthModeAuto, CloudID: testCloud, Transport: testTransport(),
	}, "https://gateway.invalid/ex/jira", func(context.Context, string) (string, error) { return testCloud, nil })
	if err == nil || !strings.Contains(err.Error(), "JIRA_CLOUD_ID") {
		t.Fatalf("err = %v, want the override refused across sites", err)
	}
}

func TestResolveAuthRequiresBothCredentials(t *testing.T) {
	cases := map[string]AuthOptions{
		"no username": {Sites: []string{"https://one.atlassian.net"}, Token: testToken},
		"no token":    {Sites: []string{"https://one.atlassian.net"}, Username: testUser},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ResolveAuth(context.Background(), opts); err == nil || !strings.Contains(err.Error(), "JIRA_USERNAME and JIRA_TOKEN") {
				t.Fatalf("err = %v, want both credentials required", err)
			}
		})
	}
}

func TestResolveAuthRejectsAnUnknownMode(t *testing.T) {
	_, err := ResolveAuth(context.Background(), AuthOptions{
		Sites: []string{"https://one.atlassian.net"}, Username: testUser, Token: testToken, AuthMode: "kerberos",
	})
	if err == nil || !strings.Contains(err.Error(), "unknown Jira auth mode") {
		t.Fatalf("err = %v, want the mode refused", err)
	}
}

func TestMyselfRejectsAProbeWithoutAnAccount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"displayName":"Anonymous"}`))
	}))
	defer server.Close()

	client := NewClient(Options{APIBase: server.URL, SiteURL: server.URL, Mode: AuthModeClassic, Username: testUser, Token: testToken, Transport: testTransport()})
	if _, err := client.Myself(context.Background()); err == nil || !strings.Contains(err.Error(), "no account id") {
		t.Fatalf("err = %v, want a malformed probe refused", err)
	}
}

func TestAPIFailureCarriesJiraMessagesWithoutCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorMessages":["The value 'ENG' does not exist for the field 'project'."]}`))
	}))
	defer server.Close()

	client := NewClient(Options{APIBase: server.URL, SiteURL: server.URL, Mode: AuthModeClassic, Username: testUser, Token: testToken, Transport: testTransport()})
	_, err := client.Search(context.Background(), "project = ENG")
	if err == nil || !strings.Contains(err.Error(), "does not exist for the field") {
		t.Fatalf("err = %v, want Jira's own message kept", err)
	}
	if strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), testUser) {
		t.Fatalf("err = %v, must not carry credentials", err)
	}
}

func TestCloudIDResolutionReadsTenantInfoAndRejectsANonUUID(t *testing.T) {
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"cloudId":"` + testCloud + `"}`))
	}))
	defer good.Close()
	cloudID, err := resolveCloudIDAt(context.Background(), "https://company.atlassian.net", good.URL)
	if err != nil || cloudID != testCloud {
		t.Fatalf("cloud ID = %q (%v), want %q", cloudID, err, testCloud)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"cloudId":"../../evil"}`))
	}))
	defer bad.Close()
	if _, err := resolveCloudIDAt(context.Background(), "https://company.atlassian.net", bad.URL); err == nil || !strings.Contains(err.Error(), "not a valid UUID") {
		t.Fatalf("err = %v, want the cloud ID validated", err)
	}
}
