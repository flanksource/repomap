package gitspec

import (
	"fmt"
	"net/url"
	"path"
	"strings"
)

var hostedProviders = map[string]string{"github.com": "github", "gitlab.com": "gitlab", "bitbucket.org": "bitbucket"}

// FromRepository builds the Git dependency source for a package.json
// "repository" field (url plus optional monorepo directory), as published in
// registry metadata.
func FromRepository(repository, directory string) (Spec, error) {
	host, slug, err := repositoryLocation(strings.TrimSpace(repository))
	if err != nil {
		return Spec{}, err
	}
	base := "git+https://" + host + "/" + slug + ".git"
	if provider, ok := hostedProviders[host]; ok {
		base = provider + ":" + slug
	}
	spec, ok, err := Parse(base)
	if err != nil {
		return Spec{}, err
	}
	if !ok {
		return Spec{}, fmt.Errorf("repository %q is not a Git source", repository)
	}
	if directory = strings.Trim(path.Clean("/"+strings.TrimSpace(directory)), "/"); directory != "" {
		spec.Params = []string{"path:" + directory}
	}
	return spec, nil
}

func repositoryLocation(repository string) (host, slug string, err error) {
	if repository == "" {
		return "", "", fmt.Errorf("package has no repository")
	}
	if provider, rest, ok := strings.Cut(repository, ":"); ok && !strings.Contains(repository, "://") && !scpGitURL.MatchString(repository) {
		for h, p := range hostedProviders {
			if p == provider {
				return h, strings.TrimSuffix(rest, ".git"), nil
			}
		}
		return "", "", fmt.Errorf("unsupported repository %q", repository)
	}
	if githubSlug.MatchString(repository) {
		return "github.com", repository, nil
	}
	if scpGitURL.MatchString(repository) {
		_, hostPath, _ := strings.Cut(repository, "@")
		host, slug, _ = strings.Cut(hostPath, ":")
		return host, strings.TrimSuffix(strings.Trim(slug, "/"), ".git"), nil
	}
	parsed, err := url.Parse(strings.TrimPrefix(repository, "git+"))
	if err != nil || parsed.Hostname() == "" {
		return "", "", fmt.Errorf("invalid repository URL %q", repository)
	}
	slug = strings.TrimSuffix(strings.Trim(parsed.Path, "/"), ".git")
	if slug == "" {
		return "", "", fmt.Errorf("invalid repository URL %q", repository)
	}
	return parsed.Hostname(), slug, nil
}
