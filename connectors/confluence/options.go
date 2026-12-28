package confluence

import (
	"fmt"
	"net/url"
	"strings"
)

// Credential styles a run may use.
const (
	AuthModeAuto    = "auto"
	AuthModeClassic = "classic"
	AuthModeScoped  = "scoped"
)

// RetryConfig tunes retries of a failed request.
type RetryConfig struct {
	MaxAttempts      int
	InitialBackoffMS int
}

// AuthOptions is what credential resolution needs: the seeds, the credentials and the
// settings each client is built with.
type AuthOptions struct {
	Seeds        []string
	Username     string
	Token        string
	AuthMode     string
	CloudID      string
	Retry        RetryConfig
	RateLimitRPM int
	Concurrency  int
}

// effectiveAuthMode is the configured style, defaulting to auto.
func (o AuthOptions) effectiveAuthMode() string {
	mode := strings.ToLower(strings.TrimSpace(o.AuthMode))
	if mode == "" {
		return AuthModeAuto
	}

	return mode
}

// siteURLs is the distinct tenant hosts of the seeds, in seed order.
func (o AuthOptions) siteURLs() []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(o.Seeds))
	for _, seed := range o.Seeds {
		site := siteURLFromSeed(seed)
		if site == "" {
			continue
		}
		host := hostOfURL(site)
		if host == "" || seen[host] {
			continue
		}
		seen[host] = true
		out = append(out, site)
	}

	return out
}

// siteURLFromSeed is the tenant URL of a seed: scheme, host and the /wiki prefix.
func siteURLFromSeed(seed string) string {
	u, err := url.Parse(seed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	path := strings.TrimSuffix(u.Path, "/")
	if path == "/wiki" || strings.HasPrefix(path, "/wiki/") {
		return fmt.Sprintf("%s://%s/wiki", u.Scheme, u.Host)
	}

	return fmt.Sprintf("%s://%s", u.Scheme, u.Host)
}

// HostForSeed returns the lower-cased host of a seed URL, or an empty string when the seed
// has none.
func HostForSeed(seed string) string {
	return hostOfURL(strings.TrimSpace(seed))
}
