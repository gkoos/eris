package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

// gatewayBaseURL is the fixed host Atlassian serves scoped API tokens from. Jira lives under
// its own path there; the Confluence gateway is a different product path on the same host.
const gatewayBaseURL = "https://api.atlassian.com/ex/jira"

// cloudIDResolveTimeout bounds the single unauthenticated request that resolves a site's
// cloud ID.
const cloudIDResolveTimeout = 15 * time.Second

// GatewayBaseURL builds the scoped-token API base for one cloud ID.
func GatewayBaseURL(cloudID string) string {
	return gatewayBaseURLFor(gatewayBaseURL, cloudID)
}

// gatewayBaseURLFor builds a gateway-shaped API base against any base, so an offline test can
// point scoped mode at its own server instead of api.atlassian.com.
func gatewayBaseURLFor(base, cloudID string) string {
	return strings.TrimSuffix(base, "/") + "/" + strings.TrimSpace(cloudID)
}

// ResolveCloudID fetches the cloud ID of a Jira Cloud site from the unauthenticated
// tenant-info endpoint at the site root — the same site-wide lookup the Confluence connector
// makes, since the cloud ID belongs to the site rather than to a product.
//
// The answer is untrusted input: the value is validated as a UUID before it is used in a
// URL, so a hostile or misconfigured answer cannot steer authenticated requests elsewhere.
func ResolveCloudID(ctx context.Context, siteURL string) (string, error) {
	return resolveCloudIDAt(ctx, siteURL, "")
}

// resolveCloudIDAt fetches the cloud ID; origin overrides the "https://<host>" the lookup is
// sent to, which is how tests keep the lookup offline.
func resolveCloudIDAt(ctx context.Context, siteURL, origin string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(siteURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("jira site URL %q is not an absolute URL", siteURL)
	}
	if strings.TrimSpace(origin) == "" {
		origin = parsed.Scheme + "://" + parsed.Host
	}
	endpoint := strings.TrimSuffix(origin, "/") + "/_edge/tenant_info"

	reqCtx, cancel := context.WithTimeout(ctx, cloudIDResolveTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("build tenant_info request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("request tenant_info from %s: %w", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("tenant_info request to %s returned status %d", endpoint, resp.StatusCode)
	}

	var payload struct {
		CloudID string `json:"cloudId"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", fmt.Errorf("decode tenant_info response from %s: %w", endpoint, err)
	}

	cloudID := strings.TrimSpace(payload.CloudID)
	if _, err := uuid.Parse(cloudID); err != nil {
		return "", fmt.Errorf("tenant_info at %s returned a value that is not a valid UUID: %q", endpoint, cloudID)
	}

	return cloudID, nil
}
