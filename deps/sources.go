package deps

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/sync/errgroup"
)

const (
	npmRegistry = "https://registry.npmjs.org"

	// sourceLookups bounds concurrent lookups: a lockfile names thousands of packages.
	sourceLookups = 16
	// sourceExamples is how many names a warning lists before it counts the rest.
	sourceExamples = 5
)

// errNoSource means everything that could name the source answered, and nothing did.
// Any other error means a lookup failed, which says nothing about the dependency.
var errNoSource = errors.New("no source repository found")

type sourceResolver struct {
	cache RemoteCache
	helm  *helmClient
}

// resolveSources sets Repository on every dependency below roots, or RepositoryError
// when a lookup failed. Projects in the scanned directory are not dependencies.
func resolveSources(ctx context.Context, roots []*Node, remote *remoteDeps) []Warning {
	pending, wanted := map[string][]*Node{}, map[string]bool{}
	var visit func(node *Node)
	visit = func(node *Node) {
		if key := sourceKey(node); key != "" {
			pending[key] = append(pending[key], node)
			// Only npm packages a scanned project names itself are looked up: a lockfile lists
			// thousands, and the registry refuses that many requests.
			switch node.Manager {
			case ManagerNPM:
				wanted[key] = wanted[key] || node.Location != nil
			case ManagerPNPM:
				wanted[key] = wanted[key] || node.Direct
			default:
				wanted[key] = true
			}
		}
		for _, child := range node.Children {
			visit(child)
		}
	}
	for _, root := range roots {
		visit(root)
	}

	maps.DeleteFunc(pending, func(key string, _ []*Node) bool { return !wanted[key] })

	resolver := sourceResolver{cache: remote.images.cache, helm: remote.charts.helm}
	var group errgroup.Group
	group.SetLimit(sourceLookups)
	for _, nodes := range pending {
		group.Go(func() error {
			repository, err := resolver.source(ctx, nodes[0])
			for _, node := range nodes {
				node.Repository = repository
				if err != nil && !errors.Is(err, errNoSource) {
					node.RepositoryError = err.Error()
				}
			}
			return nil
		})
	}
	_ = group.Wait()
	return sourceWarnings(pending)
}

// isNodeProject reports whether a node is a member of the scanned npm or pnpm workspace.
func isNodeProject(node *Node) bool { return node.Source == "workspace" || node.Source == "importer" }

// sourceKey names the lookup a node needs, if any.
func sourceKey(node *Node) string {
	if node.Depth == 0 {
		return ""
	}
	switch node.Manager {
	case ManagerGo:
		return "go:" + node.Name + "@" + node.Source
	case ManagerNPM, ManagerPNPM:
		if node.Local || isNodeProject(node) {
			return ""
		}
		return "npm:" + npmName(node) + "@" + npmOrigin(node) + " in " + node.prop("npm_registry")
	case ManagerImage, ManagerHelm:
		return remoteKey(node)
	}
	return ""
}

func (r sourceResolver) source(ctx context.Context, node *Node) (string, error) {
	switch node.Manager {
	case ManagerGo:
		return r.goSource(ctx, node)
	case ManagerImage:
		return r.imageSource(ctx, imageRefOf(node))
	case ManagerHelm:
		return r.chartSource(ctx, node)
	default:
		return r.npmSource(ctx, node)
	}
}

func (r sourceResolver) goSource(ctx context.Context, node *Node) (string, error) {
	module := node.Name
	// A replacement by another module is what is built. One by a directory is a local
	// checkout of the same module.
	if node.Source != "" && !node.Local {
		module, _, _ = strings.Cut(node.Source, "@")
	}
	if repository := repositoryURL(module); repository != "" && !strings.HasPrefix(repository, "https://gitlab.com/") {
		return repository, nil
	}
	page, err := r.cache.Fetch(ctx, "https://"+module+"?go-get=1", ttlIndex)
	if err != nil {
		return "", noSource(err)
	}
	return found(goImport(string(page), module))
}

var (
	metaTag     = regexp.MustCompile(`(?is)<meta\s[^>]*>`)
	metaName    = regexp.MustCompile(`(?i)name\s*=\s*["']?go-import["'\s>]`)
	metaContent = regexp.MustCompile(`(?i)content\s*=\s*["']([^"']+)["']`)
)

func goImport(page, module string) string {
	for _, tag := range metaTag.FindAllString(page, -1) {
		content := metaContent.FindStringSubmatch(tag)
		if !metaName.MatchString(tag) || content == nil {
			continue
		}
		// prefix, version control system, repository
		fields := strings.Fields(content[1])
		if (len(fields) == 3 || len(fields) == 4) && fields[1] == "git" && (module == fields[0] || strings.HasPrefix(module, fields[0]+"/")) {
			return cmp.Or(repositoryURL(fields[2]), otherHost(fields[2]))
		}
	}
	return ""
}

// otherHost keeps a repository address on a host whose layout is not known.
func otherHost(raw string) string {
	raw = strings.TrimPrefix(strings.TrimSpace(raw), "git+")
	if match := scpRepository.FindStringSubmatch(raw); match != nil {
		raw = "ssh://" + match[1] + "/" + match[2]
	}
	parsed, err := url.Parse(raw)
	if err != nil || !slices.Contains([]string{"https", "http", "ssh", "git"}, parsed.Scheme) || parsed.Hostname() == "" || strings.Trim(parsed.Path, "/") == "" {
		return ""
	}
	if parsed.Scheme == "ssh" || parsed.Scheme == "git" {
		parsed.Host = parsed.Hostname()
	}
	return "https://" + parsed.Host + strings.TrimSuffix(strings.TrimSuffix(parsed.Path, "/"), ".git")
}

func npmName(node *Node) string { return cmp.Or(node.PackageName, node.Name) }

func npmOrigin(node *Node) string {
	if node.Manager == ManagerNPM && node.Source != "" {
		return node.Source
	}
	if origin := node.prop("npm_origin"); origin != "" {
		return origin
	}
	for _, value := range []string{node.Version, node.Source, npmName(node)} {
		if strings.Contains(value, "://") || strings.HasPrefix(value, "git@") || shorthand.MatchString(value) {
			return value
		}
	}
	return ""
}

func (r sourceResolver) npmSource(ctx context.Context, node *Node) (string, error) {
	registry := cmp.Or(node.prop("npm_registry"), npmRegistry)
	if origin := npmOrigin(node); origin != "" {
		spec, git, err := parseNodeGitSpec(origin)
		if err != nil {
			return "", err
		}
		if git {
			return found(cmp.Or(repositoryURL(spec.Remote), otherHost(spec.Remote)))
		}
		// Only a registry tarball identifies a manifest endpoint. Arbitrary downloads do not.
		u, err := url.Parse(origin)
		if err != nil {
			return "", err
		}
		base, _, ok := strings.Cut(u.Path, "/"+npmName(node)+"/-/")
		if !ok || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return "", errNoSource
		}
		registry = (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: base}).String()
	}
	endpoint, err := url.Parse(registry)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || (endpoint.Scheme != "https" && endpoint.Scheme != "http") {
		return "", fmt.Errorf("invalid registry URL for %s", npmName(node))
	}
	body, err := r.cache.Fetch(ctx, endpoint.JoinPath(strings.ReplaceAll(npmName(node), "/", "%2f"), "latest").String(), ttlIndex)
	if err != nil {
		return "", noSource(err)
	}
	var manifest struct {
		Repository json.RawMessage `json:"repository"`
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		return "", fmt.Errorf("parse npm metadata of %s: %w", npmName(node), err)
	}
	var stated string
	if json.Unmarshal(manifest.Repository, &stated) != nil {
		var object struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(manifest.Repository, &object)
		stated = object.URL
	}
	return found(cmp.Or(repositoryURL(stated), otherHost(stated)))
}

// imageSource prefers the repository the image is named after to the one its label
// names. An image that sets no source label of its own keeps its base image's, so a
// label naming a different repository is as likely to be the base image's source.
func (r sourceResolver) imageSource(ctx context.Context, ref string) (string, error) {
	config, err := r.cache.ImageConfig(ctx, ref)
	if err != nil && !isNotFound(err) {
		return "", fmt.Errorf("read image %s: %w", ref, err)
	}
	labelled := repositoryURL(config.Labels[labelSource])
	named := namedAfterImage(ref)
	if labelled != "" && (named == "" || strings.EqualFold(labelled, named)) {
		return labelled, nil
	}
	if named != "" {
		holds, err := r.holds(ctx, named, isDockerfile)
		if err != nil {
			return "", err
		}
		if holds {
			return named, nil
		}
	}
	return found(labelled)
}

// namedAfterImage is the GitHub repository whose name an image has, on the registries
// where an image's owner is usually its GitHub owner.
func namedAfterImage(ref string) string {
	parts := strings.Split(stripImageVersion(ref), "/")
	if strings.ContainsAny(parts[0], ".:") {
		if !slices.Contains([]string{"docker.io", "index.docker.io", "ghcr.io", "quay.io"}, parts[0]) {
			return ""
		}
		parts = parts[1:]
	}
	if len(parts) < 2 {
		return ""
	}
	return "https://github.com/" + parts[0] + "/" + parts[1]
}

func (r sourceResolver) chartSource(ctx context.Context, node *Node) (string, error) {
	pages := strings.TrimSuffix(node.Source, "/")
	// Neither an OCI registry nor a source named in another manifest has an index.
	if !strings.HasPrefix(pages, "http://") && !strings.HasPrefix(pages, "https://") {
		return "", errNoSource
	}
	entry, err := r.helm.chartEntry(ctx, pages, node.Name, node.Version)
	if isNotFound(err) {
		// An index can keep recent versions only. Any version names the same source.
		entry, err = r.helm.chartEntry(ctx, pages, node.Name, ">= 0.0.0-0")
	}
	if err != nil && !isNotFound(err) {
		return "", err
	}
	for _, stated := range append(slices.Clone(entry.Sources), entry.Home) {
		if repository := repositoryURL(stated); repository != "" {
			return repository, nil
		}
	}
	// A chart served by GitHub Pages belongs to the owner of the site.
	site, err := url.Parse(pages)
	if err != nil {
		return "", fmt.Errorf("parse chart repository %s: %w", pages, err)
	}
	owner, onPages := strings.CutSuffix(site.Host, ".github.io")
	if !onPages {
		return "", errNoSource
	}
	named := "https://github.com/" + owner + "/" + node.Name
	holds, err := r.holds(ctx, named, func(file string) bool { return isChart(file, node.Name) })
	if err != nil || !holds {
		return "", cmp.Or(err, errNoSource)
	}
	return named, nil
}

// holds reports whether a repository that may not exist has a file that matches.
func (r sourceResolver) holds(ctx context.Context, repository string, matches func(string) bool) (bool, error) {
	dir, err := r.cache.GitRepo(ctx, repository, "")
	if isNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("fetch %s: %w", repository, err)
	}
	var holds bool
	err = filepath.WalkDir(dir, func(file string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		// Not ignoredDirs, which has build: a common home for Dockerfiles.
		case entry.IsDir() && slices.Contains([]string{".git", "node_modules", "vendor"}, entry.Name()):
			return filepath.SkipDir
		case !entry.IsDir() && matches(file):
			holds = true
			return filepath.SkipAll
		}
		return nil
	})
	return holds, err
}

func isDockerfile(file string) bool {
	name := filepath.Base(file)
	return name == "Dockerfile" || strings.HasPrefix(name, "Dockerfile.") || strings.HasSuffix(name, ".Dockerfile")
}

func isChart(file, name string) bool {
	return strings.EqualFold(filepath.Base(file), "chart.yaml") && readChartName(file) == name
}

var (
	scpRepository = regexp.MustCompile(`^(?:[\w.-]+@)?([\w-]+(?:\.[\w-]+)+):([^/].*)$`)
	shorthand     = regexp.MustCompile(`^(?:github:)?([\w-]+/[\w.-]+)(?:#.*)?$`)
)

// repositoryURL is the https address of the repository a URL, module path or npm
// shorthand names, without credentials, or empty when it names none.
func repositoryURL(raw string) string {
	raw = strings.TrimPrefix(strings.TrimSpace(raw), "git+")
	if match := shorthand.FindStringSubmatch(raw); match != nil {
		raw = "https://github.com/" + match[1]
	} else if !strings.Contains(raw, "://") {
		if match := scpRepository.FindStringSubmatch(raw); match != nil {
			raw = match[1] + "/" + match[2]
		}
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
	repository := strings.Trim(parsed.Path, "/")
	switch host {
	case "github.com", "bitbucket.org":
		if parts := strings.Split(repository, "/"); len(parts) > 2 {
			repository = strings.Join(parts[:2], "/")
		}
	case "gitlab.com":
		repository, _, _ = strings.Cut(repository, "/-/")
	default:
		return ""
	}
	repository = strings.TrimSuffix(repository, ".git")
	if !strings.Contains(repository, "/") {
		return ""
	}
	return "https://" + host + "/" + repository
}

func found(repository string) (string, error) {
	if repository == "" {
		return "", errNoSource
	}
	return repository, nil
}

func noSource(err error) error {
	if isNotFound(err) {
		return errNoSource
	}
	return err
}

// sourceWarnings says once per manager what has no known source, and what failed.
func sourceWarnings(pending map[string][]*Node) []Warning {
	type group struct {
		manager Manager
		reason  string
	}
	names := map[group][]string{}
	for _, nodes := range pending {
		switch node := nodes[0]; {
		case node.RepositoryError != "":
			key := group{node.Manager, "source lookup failed: " + node.RepositoryError}
			names[key] = append(names[key], node.Name)
		case node.Repository == "":
			key := group{node.Manager, errNoSource.Error()}
			names[key] = append(names[key], node.Name)
		}
	}
	warnings := make([]Warning, 0, len(names))
	for key, members := range names {
		slices.Sort(members)
		members = slices.Compact(members)
		listed := strings.Join(members[:min(len(members), sourceExamples)], ", ")
		if rest := len(members) - sourceExamples; rest > 0 {
			listed += fmt.Sprintf(" and %d more", rest)
		}
		warnings = append(warnings, Warning{Manager: key.manager, Message: key.reason + ": " + listed})
	}
	return warnings
}
