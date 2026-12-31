package jira

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ResolveAuth validates the credentials against every Jira site of the run and returns one
// client per site. Classic authenticates against the site, scoped against the gateway route
// of the site's cloud ID, and auto tries classic first.
func ResolveAuth(ctx context.Context, opts AuthOptions) (*ClientSet, error) {
	return resolveAuth(ctx, opts, gatewayBaseURL, ResolveCloudID)
}

// resolveAuth is ResolveAuth with the gateway host and the cloud-ID lookup passed in, so an
// offline test never reaches api.atlassian.com and never has to own an Atlassian site.
func resolveAuth(ctx context.Context, opts AuthOptions, gatewayBase string, resolveCloudID func(context.Context, string) (string, error)) (*ClientSet, error) {
	username := strings.TrimSpace(opts.Username)
	token := strings.TrimSpace(opts.Token)
	if username == "" || token == "" {
		return nil, errors.New("jira credentials are incomplete: JIRA_USERNAME and JIRA_TOKEN are both required")
	}
	mode, err := normalizeAuthMode(opts.AuthMode)
	if err != nil {
		return nil, err
	}

	sites := distinctSites(opts.Sites)
	if len(sites) == 0 {
		return nil, errors.New("resolve jira auth: the run has no Jira site to authenticate")
	}
	cloudID := strings.TrimSpace(opts.CloudID)
	if len(sites) > 1 && cloudID != "" && mode != AuthModeClassic {
		return nil, fmt.Errorf("JIRA_CLOUD_ID names one cloud ID, but the run reads %d Jira sites in %s mode; remove the override", len(sites), mode)
	}

	set := NewClientSet()
	for _, site := range sites {
		client, err := resolveSite(ctx, opts, site, mode, cloudID, gatewayBase, resolveCloudID)
		if err != nil {
			return nil, err
		}
		set.Add(site, client)
	}

	return set, nil
}

// resolveSite validates one site's credentials in the requested style. Auto falls back from
// classic to scoped only on an authentication rejection: a rate limit, a server error, a
// network failure or an expired context is reported as it is, not retried through the
// gateway.
func resolveSite(ctx context.Context, opts AuthOptions, site, mode, cloudIDOverride, gatewayBase string, resolveCloudID func(context.Context, string) (string, error)) (*Client, error) {
	classic := func() (*Client, error) {
		client := NewClient(Options{
			APIBase: site, SiteURL: site, Mode: AuthModeClassic,
			Username: strings.TrimSpace(opts.Username), Token: strings.TrimSpace(opts.Token),
			Transport: opts.Transport,
		})
		if _, err := client.Myself(ctx); err != nil {
			return nil, err
		}

		return client, nil
	}
	scoped := func() (*Client, error) {
		cloudID := cloudIDOverride
		if cloudID == "" {
			resolved, err := resolveCloudID(ctx, site)
			if err != nil {
				return nil, fmt.Errorf("resolve cloud ID for site %s: %w", site, err)
			}
			cloudID = resolved
		}
		client := NewClient(Options{
			APIBase: gatewayBaseURLFor(gatewayBase, cloudID), SiteURL: site, Mode: AuthModeScoped,
			Username: strings.TrimSpace(opts.Username), Token: strings.TrimSpace(opts.Token),
			Transport: opts.Transport,
		})
		if _, err := client.Myself(ctx); err != nil {
			return nil, err
		}

		return client, nil
	}

	switch mode {
	case AuthModeClassic:
		client, err := classic()
		if err != nil {
			return nil, fmt.Errorf("jira classic authentication against %s: %w", site, err)
		}

		return client, nil
	case AuthModeScoped:
		client, err := scoped()
		if err != nil {
			return nil, fmt.Errorf("jira scoped authentication against %s: %w", site, err)
		}

		return client, nil
	default:
		client, classicErr := classic()
		if classicErr == nil {
			return client, nil
		}
		if !IsAuthFailure(classicErr) {
			return nil, fmt.Errorf("validate jira credentials against %s: %w", site, classicErr)
		}
		scopedClient, scopedErr := scoped()
		if scopedErr == nil {
			return scopedClient, nil
		}

		return nil, fmt.Errorf("jira credentials were rejected in classic mode (%v) and in scoped mode (%v)", classicErr, scopedErr)
	}
}

func normalizeAuthMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", AuthModeAuto:
		return AuthModeAuto, nil
	case AuthModeClassic:
		return AuthModeClassic, nil
	case AuthModeScoped:
		return AuthModeScoped, nil
	default:
		return "", fmt.Errorf("unknown Jira auth mode %q (available: auto, classic, scoped)", mode)
	}
}

// distinctSites keeps one spelling of each site, in the order given, so a run naming the
// same site twice authenticates once. Three sites spelled with different case fold to one.
func distinctSites(sites []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(sites))
	for _, raw := range sites {
		site := strings.TrimSuffix(strings.TrimSpace(raw), "/")
		if site == "" {
			continue
		}
		key := strings.ToLower(site)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, site)
	}

	return out
}
