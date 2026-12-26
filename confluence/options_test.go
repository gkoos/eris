package confluence

import "testing"

func TestSiteURLFromSeedKeepsOnlyTheWikiPrefix(t *testing.T) {
	cases := map[string]string{
		"https://tenant.atlassian.net/spaces/S/pages/123":            "https://tenant.atlassian.net",
		"https://tenant.atlassian.net/spaces/S/pages/123/Title":      "https://tenant.atlassian.net",
		"https://tenant.atlassian.net/wiki/spaces/S/pages/123/Title": "https://tenant.atlassian.net/wiki",
		"https://tenant.atlassian.net/wiki":                          "https://tenant.atlassian.net/wiki",
		"https://tenant.atlassian.net":                               "https://tenant.atlassian.net",
		"":                                                           "",
	}
	for seed, want := range cases {
		if got := siteURLFromSeed(seed); got != want {
			t.Errorf("siteURLFromSeed(%q) = %q, want %q", seed, got, want)
		}
	}
}

func TestSiteURLsDeduplicatesByHost(t *testing.T) {
	opts := AuthOptions{Seeds: []string{
		"https://tenant.atlassian.net/wiki/spaces/S/pages/1",
		"https://Tenant.Atlassian.net/spaces/S/pages/2",
	}}
	if sites := opts.siteURLs(); len(sites) != 1 {
		t.Fatalf("siteURLs = %v, want one site for one tenant", sites)
	}
}
