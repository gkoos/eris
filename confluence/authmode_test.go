package confluence

import (
	"context"
	"strings"
	"testing"
)

func TestResolveAuthRejectsAGlobalCloudIDForSeveralHosts(t *testing.T) {
	_, err := resolveAuthForHosts(context.Background(), AuthOptions{
		Seeds: []string{
			"https://a.atlassian.net/wiki/spaces/S/pages/1",
			"https://b.atlassian.net/wiki/spaces/S/pages/2",
		},
		CloudID:  "11111111-1111-1111-1111-111111111111",
		Username: "user",
		Token:    "token",
	}, "https://api.atlassian.com")
	if err == nil || !strings.Contains(err.Error(), "cloud ID override") {
		t.Fatalf("err = %v, want the cloud ID override rejected across hosts", err)
	}
}
