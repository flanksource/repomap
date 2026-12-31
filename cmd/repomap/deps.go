package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/api"
	depgraph "github.com/flanksource/repomap/deps"
)

type DepsOptions struct {
	Recursive       bool     `json:"recursive,omitempty" flag:"recursive" help:"Follow go.work use entries, including modules outside the scan directory"`
	Path            string   `json:"path" args:"true" help:"Path to scan (defaults to current directory)"`
	Manager         []string `json:"manager,omitempty" flag:"manager" help:"Dependency manager to include: go, maven, gradle, npm, pnpm, actions, image/docker, helm (repeatable or comma-separated)"`
	Depth           int      `json:"depth,omitempty" flag:"depth" default:"1" help:"Maximum dependency depth (1 = direct only, 0 = unlimited)"`
	Filter          []string `json:"filter,omitempty" flag:"filter" help:"Dependency filter patterns matched against id, name, version, manager, source, or path; supports comma-separated values and !exclusions"`
	Kind            []string `json:"kind,omitempty" flag:"kind,k" help:"Filter image/helm dependencies by Kubernetes kind, e.g. HelmRelease,Deployment (MatchItem syntax)"`
	Namespace       []string `json:"namespace,omitempty" flag:"namespace,n" help:"Filter image/helm dependencies by namespace (MatchItem syntax)"`
	Name            []string `json:"name,omitempty" flag:"name" help:"Filter image/helm dependencies by resource name (MatchItem syntax)"`
	Selector        []string `json:"selector,omitempty" flag:"selector,l" help:"Filter image/helm dependencies by label selector, e.g. app=nginx"`
	Flat            bool     `json:"flat,omitempty" flag:"flat" help:"Export a flat node list with edges instead of the dependency tree"`
	IncludeIndirect bool     `json:"include_indirect,omitempty" flag:"include-indirect" help:"Include Go indirect requirements in --depth 1 listings (ignored at other depths)"`
	Sources         bool     `json:"sources,omitempty" flag:"sources" help:"Look up the source repository of Go, image, Helm and direct npm and pnpm dependencies (reads registries and may clone repositories)"`
	ShowDuplicates  bool     `json:"show_duplicates,omitempty" flag:"show-duplicates" help:"Render every occurrence of duplicated dependencies and report duplicates/conflicts (default: collapse to a single resolved node with no duplicate reporting)"`
}

type DepsUpdateOptions struct {
	Recursive   bool     `json:"recursive,omitempty" flag:"recursive" help:"Follow go.work use entries, including modules in sibling repositories"`
	Update      bool     `json:"update,omitempty" flag:"update" help:"Apply the latest selected updates without prompting (alias for -y)"`
	Security    bool     `json:"security,omitempty" flag:"security" help:"Update dependencies affected by open GitHub Dependabot alerts"`
	Repository  string   `json:"repo,omitempty" flag:"repo" help:"GitHub owner/name (defaults to origin; requires --security)"`
	Args        []string `json:"args" args:"true" help:"Optional dependency MatchItem expression followed by optional path"`
	Manager     []string `json:"manager,omitempty" flag:"manager" help:"Dependency manager to update: go, npm, pnpm, actions, image/docker, helm (repeatable or comma-separated)"`
	Filter      []string `json:"filter,omitempty" flag:"filter" help:"Dependency filter patterns (MatchItem syntax) matched against name, manager, manager:name, manager:name@version, scope, and version; use path:/file: for manifest paths; supports comma-separated values and !exclusions"`
	Kind        []string `json:"kind,omitempty" flag:"kind,k" help:"Filter image/helm targets by kind, e.g. HelmRelease,Deployment (MatchItem syntax)"`
	Namespace   []string `json:"namespace,omitempty" flag:"namespace,n" help:"Filter image/helm targets by namespace (MatchItem syntax)"`
	Name        []string `json:"name,omitempty" flag:"name" help:"Filter image/helm targets by resource name (MatchItem syntax)"`
	Selector    []string `json:"selector,omitempty" flag:"selector,l" help:"Filter image/helm targets by label selector, e.g. app=nginx"`
	Image       []string `json:"image,omitempty" flag:"image" help:"Only container images matching this repo pattern (MatchItem syntax)"`
	Chart       []string `json:"chart,omitempty" flag:"chart" help:"Only Helm charts matching this name (MatchItem syntax)"`
	Latest      bool     `json:"latest,omitempty" flag:"latest" help:"Select highest stable versions automatically; Go conflicts still prompt (skips Git sourced npm/pnpm dependencies)"`
	Stable      bool     `json:"stable,omitempty" flag:"stable" help:"Alias for --latest"`
	Yes         bool     `json:"yes,omitempty" flag:"yes,y" help:"Skip the selection tree and apply the highest stable version to every matched dependency"`
	Interactive bool     `json:"interactive,omitempty" flag:"interactive,i" help:"Show every dependency in the selection tree, including those with no newer version"`
	Version     string   `json:"version,omitempty" flag:"version" help:"Apply a concrete version; Go conflicts still prompt unless -y (Git sourced npm/pnpm dependencies require the interactive v SHA picker)"`
	Source      string   `json:"source,omitempty" flag:"source" help:"Switch matched dependencies to their published release (remote: drop link:/file: specs, go.work use and local replace) or to a checkout under --local-root (local); only dependencies that can make the switch are matched"`
	LocalRoot   string   `json:"local_root,omitempty" flag:"local-root" help:"Directory holding local checkouts as <host>/<owner>/<repo> (default: $(go env GOPATH)/src)"`
	Check       bool     `json:"check" flag:"check" help:"Resolve and list available updates without prompting or writing (skips Git sourced npm/pnpm dependencies)"`
	DryRun      bool     `json:"dry_run" flag:"dry-run" help:"Show planned dependency updates without running package-manager commands"`
}

func (opts DepsOptions) GetName() string { return "deps" }

func (opts DepsUpdateOptions) GetName() string { return "update [expr] [path]" }

func (opts DepsOptions) Help() api.Text {
	return clicky.Text(`Generate dependency graphs for Go, Maven, Gradle, npm, pnpm, Actions, image, and Helm dependencies.

Repomap auto-detects supported manifests below the selected path and resolves
dependency graphs from local manifest and lockfile content without running
package-manager commands. Image and Helm dependencies are discovered from
git-tracked Kubernetes manifests. GitHub Actions dependencies are read from
workflow and composite-action YAML files.

For Go, Maven, and Gradle, --depth other than 1 resolves transitive dependencies
by shelling out to the package manager (go mod graph, mvn dependency:tree,
gradle dependencies). The tool must be installed; rerun with --depth 1 for
offline direct-only output.

For Helm charts and container images, --depth other than 1 additionally recurses
into remote dependencies: subcharts are fetched from their Helm repositories and
image base images are resolved from registry labels and Dockerfile FROM
directives (cloning source repos). Fetches are cached under the user cache dir;
failures degrade to warnings. Use --depth 1 to stay fully offline.

The command uses the normal Clicky output flow. Use --json to write structured
JSON to stdout, for example:

  repomap deps --json > out.json

By default the JSON export contains the dependency tree under "roots". Use --flat
to export a flat "nodes" list plus "edges" instead of the tree.

Shared dependencies are collapsed to their resolved (shallowest) occurrence: the
resolved node is tagged with the number of other parents and each parent that
hid a duplicate shows a trailing count. Use --show-duplicates to render every
occurrence instead.

Image and Helm dependencies discovered from Kubernetes manifests can be narrowed
by resource metadata with --kind/--namespace/--name/--selector (MatchItem
syntax). These filters only match manifest-sourced targets; Chart.yaml chart
directories have no Kubernetes metadata and are excluded whenever any of them is
set.

EXAMPLES:
  repomap deps
  repomap deps ./service --manager go
  repomap deps --manager npm,pnpm --depth 0
  repomap deps --manager go --depth 0 --flat --json
  repomap deps --manager go --include-indirect
  repomap deps --depth 0 --manager go --show-duplicates
  repomap deps --manager image,helm ./clusters/prod
  repomap deps --manager helm -k HelmRelease -n default
  repomap deps --filter 'github.com/flanksource/*,!*test*'
  repomap deps --manager helm,image --sources --flat --json`)
}

func (opts DepsUpdateOptions) Help() api.Text {
	return clicky.Text(`Update direct package, GitHub Actions, image, and Helm chart dependencies.

Use --security to select dependencies affected by open GitHub Dependabot alerts.
Use --recursive to follow go.work use entries into sibling modules. Each GitHub
checkout supplies its own alerts; --repo cannot override multiple repositories.
Transitive findings include their Go import or Node lockfile dependency chains.
Container image security updates use Trivy and support Kubernetes/Flux manifests
and Dockerfile FROM/ARG base images. --manager image requires no GitHub token.
Use --security --manager image --update to apply a compatible image upgrade
that removes vulnerabilities without introducing new ones. Remaining findings
are reported, and edits pin the scanned digest. --update is an alias for -y.
Set GITHUB_TOKEN or GH_TOKEN with Dependabot alerts read permission. The repository
defaults to origin; override it with --repo owner/name. All severities are included.
Security updates target the latest safe stable release, including Go indirect
requirements. Node transitives and unsupported sources are reported for manual
remediation. Local resolved versions are checked so stale alerts cause no bump.
Use --security --check to inspect, --security -y --dry-run to preview commands,
and --security -y to apply. Unsafe explicit versions and Git SHA selections are
refused. --check and --dry-run never write or stage.

Dependencies are narrowed with --filter and/or the optional positional expr;
both use commons MatchItem syntax, accept comma-separated values and
!exclusions, and are combined into a single pattern set. Patterns are matched
against dependency names, manager-qualified names, versions, and scopes.
Manifest path matching is explicit with path:<pattern> or file:<pattern>. With
no patterns, every matched dependency is considered. Image and Helm targets (from git-tracked
Kubernetes/Flux manifests, including HelmRelease spec.chartRef OCIRepository and
HelmChart sources) can be further narrowed with --kind/--namespace/--name/
--selector and the --image/--chart name patterns.

By default repomap opens a selection tree grouping dependencies under their
manifest. Each row shows the version it will move to — the highest stable
release — and both decisions are made on that one screen, so nothing is applied
until you confirm:

  space       toggle the row          n / s   target the highest stable version
  a           toggle the manifest     v       pick a version or Git commit (SHA)
  ctrl+a      toggle everything       /       filter
  h / l       collapse / expand       enter   confirm      esc  cancel

Rows with only pre-releases newer than the current version show "no stable
version" and need an explicit pick with v. A dependency declared in several
manifests at the same version is one decision: picking its version answers every
occurrence. Occurrences sitting at different current versions stay separate.

Use -i (or --interactive) to show every discovered dependency, including rows
with no newer version. These rows are marked "up to date" and are skipped if
selected. -i cannot be combined with --check, --latest/--stable, -y, or --version.

The actions manager discovers external step actions, reusable workflow jobs,
and composite-action steps. --latest takes the newest stable full release tag;
--version accepts an advertised tag. Existing full-SHA pins remain SHA-pinned
and their version comments are updated. Local, Docker, and non-version refs
are reported as skipped. A SHA with no matching version tag fails automatic
resolution rather than guessing its current version.

For Go modules and Git sourced npm/pnpm dependencies, press v and select Git
commit (SHA). Choose a branch or advertised GitHub pull request / GitLab merge
request head, then a recent commit. The full SHA is pinned. Git sourced Node
dependencies require this interactive choice; --check and --latest skip them,
and --version rejects them.

Append #<ref> to the expr to pin Go, npm, and pnpm dependencies headlessly:
#<number> takes a GitHub pull request / GitLab merge request head, a full
40-character SHA is used as-is, and anything else is a branch or tag. The ref
is resolved with git ls-remote against each dependency's repository (the Go
module origin, the declared Git source, or the npm registry "repository"
field) and the full SHA is pinned; registry Node dependencies switch to a Git
source, keeping a monorepo directory as pnpm "&path:<dir>". A pull request or
SHA must match dependencies from a single repository. Combine with --dry-run
to preview; it cannot be combined with --latest, --version, -i, --check,
--source, or --security.

Use -y (or --latest/--stable) to skip the tree and take the highest stable
version for everything, or --version to apply a concrete version. Confirmed
updates are applied together, batching the dependencies of a manifest into one
package-manager run, then only the updater's changes are staged, preserving
existing staged and unstaged work. pnpm catalogs retain their references and
share the workspace lockfile. --dry-run and --check never write or stage.
Update and staging failures return nonzero; written files remain for review.

Go merge and staging conflicts open a recovery menu, including with --latest,
--stable, or --version. Review diffs, retry manual resolution, choose an available
Git index side, regenerate go.sum from a valid go.mod, or skip/abort. Replacing
or staging complete files requires a preview confirmation that includes existing
user edits. -y/--yes/--update never prompt or resolve conflicts automatically.
Headless runs report recovery commands; --check/--dry-run never resolve conflicts.

Use --check to list updateable dependencies without prompting or writing.

EXAMPLES:
  repomap deps update --filter 'github.com/flanksource/*'
  repomap deps update --filter '*flanksource*,!*test*' --check
  repomap deps update 'github.com/flanksource/*'
  repomap deps update '*' --check
  repomap deps update --manager helm -k HelmRelease --latest
  repomap deps update --manager actions --check .github/workflows
  repomap deps update -y
  repomap deps update -i
  repomap deps update --manager image -n default --version 1.27.0
  repomap deps update 'path:apps/*/package.json'
  repomap deps update 'helm:mission-control' --manager helm
  repomap deps update 'npm:@flanksource/*' ./web --manager npm
  repomap deps update '@flanksource/clicky-ui#126' --dry-run
  repomap deps update 'github.com/flanksource/clicky#main'
  repomap deps update 'left-pad,!*beta*' --dry-run`)
}

func init() {
	cmd := clicky.AddNamedCommandWithContext("deps", rootCmd, DepsOptions{}, runDeps)
	cmd.Short = "Generate dependency graphs for Go, Maven, Gradle, npm, pnpm, and Actions projects"

	updateCmd := clicky.AddNamedCommandWithContext("update", cmd, DepsUpdateOptions{}, runDepsUpdate)
	updateCmd.Short = "Update direct package, GitHub Actions, image, and Helm chart dependencies"

	registerDepsDiff(cmd)
}

func runDeps(ctx context.Context, opts DepsOptions) (*depgraph.Export, error) {
	if opts.Path == "" {
		opts.Path = "."
	}
	path, err := resolvePath(opts.Path)
	if err != nil {
		return nil, err
	}
	managers, err := parseManagers(opts.Manager)
	if err != nil {
		return nil, err
	}
	return depgraph.Scan(ctx, path, depgraph.Options{
		Recursive:       opts.Recursive,
		Managers:        managers,
		MaxDepth:        opts.Depth,
		Filters:         splitCommaArgs(opts.Filter),
		Kind:            opts.Kind,
		Namespace:       opts.Namespace,
		Name:            opts.Name,
		Selector:        opts.Selector,
		Flat:            opts.Flat,
		IncludeIndirect: opts.IncludeIndirect,
		ShowDuplicates:  opts.ShowDuplicates,
		Sources:         opts.Sources,
	})
}

func runDepsUpdate(ctx context.Context, opts DepsUpdateOptions) (any, error) {
	expr, rawPath, err := parseDepsUpdateArgs(opts.Args)
	if err != nil {
		return nil, err
	}
	expr, gitRef, err := splitGitRefExpr(expr)
	if err != nil {
		return nil, err
	}
	if gitRef != "" && (opts.Latest || opts.Stable) {
		return nil, fmt.Errorf("a #<ref> pin cannot be combined with --latest or --stable")
	}
	path, err := resolvePath(rawPath)
	if err != nil {
		return nil, err
	}
	managers, err := parseUpdateManagers(opts.Manager)
	if err != nil {
		return nil, err
	}
	source, err := depgraph.ParseUpdateSource(opts.Source)
	if err != nil {
		return nil, err
	}
	plans, err := depgraph.Update(ctx, path, depgraph.UpdateOptions{
		Source:           source,
		LocalRoot:        opts.LocalRoot,
		Recursive:        opts.Recursive,
		Security:         opts.Security,
		Repository:       opts.Repository,
		Managers:         managers,
		Filters:          updateFilters(opts.Filter, expr),
		Kind:             opts.Kind,
		Namespace:        opts.Namespace,
		Name:             opts.Name,
		Selector:         opts.Selector,
		Image:            opts.Image,
		Chart:            opts.Chart,
		NoConflictPrompt: opts.Yes || opts.Update,
		Latest:           opts.Latest || opts.Stable || (opts.Yes || opts.Update) && opts.Version == "" && gitRef == "",
		GitRef:           gitRef,
		Interactive:      opts.Interactive,
		Version:          opts.Version,
		Check:            opts.Check,
		DryRun:           opts.DryRun,
	})
	if err != nil {
		return nil, err
	}
	return depgraph.UpdatePlans(plans), nil
}

// updateFilters combines --filter values with the optional positional expr into
// one MatchItem pattern set. Patterns are forwarded raw because depgraph.Update
// already comma-splits and trims them.
func updateFilters(filter []string, expr string) []string {
	out := append([]string{}, filter...)
	if expr != "" {
		out = append(out, expr)
	}
	return out
}

// splitGitRefExpr splits a trailing #<ref> (pull request number, branch, tag, or
// full commit SHA) off the positional expr, e.g. "@flanksource/clicky-ui#126".
func splitGitRefExpr(expr string) (pattern, ref string, err error) {
	pattern, ref, found := strings.Cut(expr, "#")
	if !found {
		return expr, "", nil
	}
	switch {
	case strings.TrimSpace(ref) == "" || strings.ContainsAny(ref, "#,&\t "):
		return "", "", fmt.Errorf("invalid Git ref in %q: expected <pattern>#<pr|branch|tag|sha>", expr)
	case strings.TrimSpace(pattern) == "" || strings.Contains(pattern, ","):
		return "", "", fmt.Errorf("%q: a #<ref> pin needs a single dependency pattern before the #", expr)
	}
	return pattern, ref, nil
}

// parseDepsUpdateArgs interprets the optional positional [expr] [path]. With one
// argument, an existing directory is treated as the path and anything else as the
// expression, so `deps update ./clusters` and `deps update 'left-pad'` both work.
func parseDepsUpdateArgs(args []string) (expr, path string, err error) {
	switch len(args) {
	case 0:
		return "", ".", nil
	case 1:
		if isExistingDir(args[0]) {
			return "", args[0], nil
		}
		return args[0], ".", nil
	case 2:
		return args[0], args[1], nil
	default:
		return "", "", fmt.Errorf("expected [expr] [path], got %d arguments", len(args))
	}
}

func isExistingDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func parseManagers(values []string) ([]depgraph.Manager, error) {
	parts := splitCommaArgs(values)
	if len(parts) == 0 {
		return nil, nil
	}
	out := make([]depgraph.Manager, 0, len(parts))
	for _, part := range parts {
		manager := depgraph.Manager(strings.ToLower(part))
		switch manager {
		case "docker":
			out = append(out, depgraph.ManagerImage)
		case depgraph.ManagerGo, depgraph.ManagerMaven, depgraph.ManagerGradle, depgraph.ManagerNPM, depgraph.ManagerPNPM, depgraph.ManagerActions, depgraph.ManagerImage, depgraph.ManagerHelm:
			out = append(out, manager)
		default:
			return nil, fmt.Errorf("unsupported dependency manager %q (expected go, maven, gradle, npm, pnpm, actions, image/docker, or helm)", part)
		}
	}
	return out, nil
}

func parseUpdateManagers(values []string) ([]depgraph.Manager, error) {
	parts := splitCommaArgs(values)
	if len(parts) == 0 {
		return nil, nil
	}
	out := make([]depgraph.Manager, 0, len(parts))
	for _, part := range parts {
		manager := depgraph.Manager(strings.ToLower(part))
		switch manager {
		case "docker":
			out = append(out, depgraph.ManagerImage)
		case depgraph.ManagerGo, depgraph.ManagerNPM, depgraph.ManagerPNPM, depgraph.ManagerActions, depgraph.ManagerImage, depgraph.ManagerHelm:
			out = append(out, manager)
		default:
			return nil, fmt.Errorf("unsupported dependency update manager %q (expected go, npm, pnpm, actions, image/docker, or helm)", part)
		}
	}
	return out, nil
}

func splitCommaArgs(values []string) []string {
	var out []string
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}
