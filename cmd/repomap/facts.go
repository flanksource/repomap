package main

import (
	"context"

	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/api"
	depgraph "github.com/flanksource/repomap/deps"
)

type FactsOptions struct {
	// No default: tag — a positional field carrying one has its positional value
	// silently discarded. An empty path means the current directory.
	Path       string   `json:"path" args:"true" help:"Path inside the repository to collect facts for (defaults to current directory)"`
	Security   bool     `json:"security,omitempty" flag:"security" help:"Include open GitHub Dependabot alerts projected onto dependencies (requires GITHUB_TOKEN or GH_TOKEN)"`
	Repository string   `json:"repo,omitempty" flag:"repo" help:"GitHub owner/name for --security (defaults to origin)"`
	Manager    []string `json:"manager,omitempty" flag:"manager" help:"Dependency manager to include: go, maven, gradle, npm, pnpm, actions, image/docker, helm (repeatable or comma-separated)"`
	Depth      int      `json:"depth,omitempty" flag:"depth" default:"1" help:"Maximum dependency depth (1 = direct only and offline, 0 = unlimited and may run go/mvn/gradle and fetch remote charts)"`
}

func (opts FactsOptions) GetName() string { return "facts [path]" }

func (opts FactsOptions) Help() api.Text {
	return clicky.Text(`Collect the repository facts uir publishes: git root state, manifest hashes, direct and
transitive dependencies with declaration locations, Kubernetes resources with their containers and
images, and (with --security) Dependabot alerts mapped onto dependencies.

Every location is a repository-relative slash path with a 1-based line and UTF-16 column range.
Read-only: nothing is written and no dependency is updated.

EXAMPLES:
  repomap facts . --json
  repomap facts ./services/api --manager go,npm --json
  repomap facts . --security --json`)
}

func init() {
	cmd := clicky.AddNamedCommandWithContext("facts", rootCmd, FactsOptions{}, runFacts)
	cmd.Short = "Collect dependency, resource and security facts with source locations"
	cmd.Annotations = map[string]string{"clicky/tool-read-only-hint": "true"}
}

func runFacts(ctx context.Context, opts FactsOptions) (*depgraph.FactSet, error) {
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
	return depgraph.Facts(ctx, path, depgraph.FactsOptions{
		Security: opts.Security,
		Update:   depgraph.UpdateOptions{Repository: opts.Repository, Managers: managers},
		Scan:     depgraph.Options{Managers: managers, MaxDepth: opts.Depth},
	})
}
