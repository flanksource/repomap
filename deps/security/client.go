package security

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/flanksource/commons/http"
)

type Client struct{ BaseURL, Token string }

var repositoryPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
var nextLink = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

func Repository(remote string) (string, error) {
	remote = strings.TrimSuffix(strings.TrimSpace(remote), ".git")
	for _, prefix := range []string{"https://github.com/", "ssh://git@github.com/", "git@github.com:"} {
		if strings.HasPrefix(remote, prefix) {
			remote = strings.TrimPrefix(remote, prefix)
			break
		}
	}
	if !repositoryPattern.MatchString(remote) {
		return "", fmt.Errorf("expected GitHub owner/name, received %q; use --repo", remote)
	}
	return remote, nil
}

func (c Client) Alerts(ctx context.Context, repository string) ([]Alert, error) {
	repository, err := Repository(repository)
	if err != nil {
		return nil, err
	}
	if c.Token == "" {
		c.Token = strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	}
	if c.Token == "" {
		c.Token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
	}
	if c.Token == "" {
		return nil, fmt.Errorf("dependabot alerts require GITHUB_TOKEN or GH_TOKEN with Dependabot alerts read permission")
	}
	if c.BaseURL == "" {
		c.BaseURL = "https://api.github.com"
	}
	client := http.NewClient().Timeout(30*time.Second).Header("Authorization", "Bearer "+c.Token).Header("Accept", "application/vnd.github+json").Header("X-GitHub-Api-Version", "2026-03-10")
	next := strings.TrimSuffix(c.BaseURL, "/") + "/repos/" + repository + "/dependabot/alerts?state=open&per_page=100"
	var alerts []Alert
	seen := map[string]bool{}
	for next != "" {
		if seen[next] {
			return nil, fmt.Errorf("dependabot pagination repeated a cursor")
		}
		seen[next] = true
		resp, err := client.R(ctx).Get(next)
		if err != nil {
			return nil, fmt.Errorf("fetch Dependabot alerts: %w", err)
		}
		if resp.StatusCode != 200 {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("fetch Dependabot alerts: HTTP %d; verify repository access and Dependabot alerts read permission", resp.StatusCode)
		}
		body, err := resp.AsString()
		if err != nil {
			return nil, err
		}
		var page []Alert
		if err := json.Unmarshal([]byte(body), &page); err != nil || strings.TrimSpace(body) == "null" {
			return nil, fmt.Errorf("invalid Dependabot response: %s", body)
		}
		for _, alert := range page {
			if alert.Number <= 0 || alert.State == "" || alert.Dependency.Manifest == "" || alert.Dependency.Package.Name == "" {
				return nil, fmt.Errorf("invalid Dependabot alert metadata")
			}
			if alert.State == "open" && alert.Advisory.Withdrawn == nil {
				alerts = append(alerts, alert)
			}
		}
		next, err = paginationURL(resp.Header.Get("Link"), c.BaseURL)
		if err != nil {
			return nil, err
		}
	}
	return alerts, nil
}

func paginationURL(header, base string) (string, error) {
	match := nextLink.FindStringSubmatch(header)
	if len(match) == 0 {
		if strings.Contains(header, `rel="next"`) {
			return "", fmt.Errorf("malformed Dependabot pagination")
		}
		return "", nil
	}
	u, err := url.Parse(match[1])
	if err != nil {
		return "", err
	}
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	if u.Host != b.Host || u.Scheme != b.Scheme {
		return "", fmt.Errorf("dependabot pagination changed API origin")
	}
	return u.String(), nil
}
