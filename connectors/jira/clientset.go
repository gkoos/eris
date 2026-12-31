package jira

import (
	"net/url"
	"strings"
)

// Credential styles a Jira source can use.
const (
	// AuthModeAuto tries classic first and falls back to scoped only when Jira rejects the
	// credentials outright. It is the default.
	AuthModeAuto = "auto"
	// AuthModeClassic authenticates against the site itself.
	AuthModeClassic = "classic"
	// AuthModeScoped authenticates through the Atlassian gateway route of the site's cloud ID.
	AuthModeScoped = "scoped"
)

// AuthOptions are what a run needs to authenticate to every Jira site it reads.
type AuthOptions struct {
	// Sites are the Jira site roots of the run, one per distinct site.
	Sites    []string
	Username string
	Token    string
	// AuthMode is auto, classic or scoped; empty means auto.
	AuthMode string
	// CloudID overrides the cloud ID scoped mode would resolve from the site. It is refused
	// when the run reads several distinct sites, because one override can only name one.
	CloudID   string
	Transport TransportOptions
}

// ClientSet holds one validated client per Jira site of a run. Each source reads through the
// client of its own site, so a run can span several Jira sites.
type ClientSet struct {
	bySite map[string]*Client
	order  []string
}

// NewClientSet returns an empty set.
func NewClientSet() *ClientSet {
	return &ClientSet{bySite: map[string]*Client{}}
}

// Add binds one validated client to its site.
func (s *ClientSet) Add(siteURL string, client *Client) {
	site := strings.TrimSuffix(strings.TrimSpace(siteURL), "/")
	if _, exists := s.bySite[site]; !exists {
		s.order = append(s.order, site)
	}
	s.bySite[site] = client
}

// Sites lists the sites the set holds a client for, in the order they were resolved.
func (s *ClientSet) Sites() []string {
	return append([]string(nil), s.order...)
}

// ForSite returns the client for one site, matched exactly or by host when the caller's
// spelling differs only in a trailing slash or letter case. Nil when the set has none.
func (s *ClientSet) ForSite(siteURL string) *Client {
	if s == nil {
		return nil
	}
	site := strings.TrimSuffix(strings.TrimSpace(siteURL), "/")
	if client, ok := s.bySite[site]; ok {
		return client
	}
	for _, candidate := range s.order {
		if strings.EqualFold(hostOf(candidate), hostOf(site)) {
			return s.bySite[candidate]
		}
	}

	return nil
}

func hostOf(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}

	return strings.ToLower(parsed.Host)
}
