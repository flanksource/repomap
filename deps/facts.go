package deps

import (
	"context"
	"path/filepath"

	"github.com/flanksource/repomap/deps/security"
	"github.com/flanksource/repomap/kubernetes"
)

// FactsVersion versions the FactSet contract consumed by `repomap uir`.
const FactsVersion = "1"

// Location is a declaration site: a repo-relative slash path and a 1-based,
// end-exclusive line/column range (columns are UTF-16 units, as uir expects).
type Location struct {
	File        string `json:"file"`
	StartLine   int    `json:"start_line"`
	StartColumn int    `json:"start_column"`
	EndLine     int    `json:"end_line"`
	EndColumn   int    `json:"end_column"`
}

type FactsOptions struct {
	Security bool
	// Update overrides the security lookup (AlertSource, ImageScanner, Runner)
	// for tests; Security/Check are forced by Facts.
	Update UpdateOptions
	Scan   Options
	// References lists the Kubernetes references of the repository at root.
	// It is a hook because rendering what is deployed is not a dependency concern.
	References func(ctx context.Context, root string) ([]FactReference, error)
}

// FactSet is everything `repomap uir` publishes for one repository.
type FactSet struct {
	Version         string           `json:"version"`
	Root            FactRoot         `json:"root"`
	Manifests       []FactManifest   `json:"manifests"`
	Dependencies    []FactDependency `json:"dependencies"`
	Edges           []Edge           `json:"edges,omitempty"`
	Resources       []FactResource   `json:"resources,omitempty"`
	References      []FactReference  `json:"references,omitempty"`
	SecurityUpdates []FactSecurity   `json:"security_updates,omitempty"`
	Warnings        []Warning        `json:"warnings,omitempty"`
}

type FactRoot struct {
	// Dir is the absolute repository root; every Location.File is relative to it.
	Dir       string `json:"dir"`
	Remote    string `json:"remote,omitempty"`
	Commit    string `json:"commit,omitempty"`
	Dirty     bool   `json:"dirty"`
	DirtyTime string `json:"dirty_time,omitempty"`
}

// FactManifest is a file a fact is located in, with the SHA-256 of its bytes.
type FactManifest struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type FactDependency struct {
	ID       string    `json:"id"`
	Manager  Manager   `json:"manager"`
	Name     string    `json:"name"`
	Version  string    `json:"version,omitempty"`
	Scope    string    `json:"scope,omitempty"`
	Project  string    `json:"project,omitempty"`
	Direct   bool      `json:"direct,omitempty"`
	Dev      bool      `json:"dev,omitempty"`
	Indirect bool      `json:"indirect,omitempty"`
	Location *Location `json:"location,omitempty"`
}

type FactResource struct {
	Ref        kubernetes.KubernetesRef `json:"ref"`
	Location   Location                 `json:"location"`
	Containers []FactContainer          `json:"containers,omitempty"`
}

// FactReference is one Kubernetes object naming another on the same cluster.
type FactReference struct {
	// Kind is the relationship, such as k8s.uses_config.
	Kind    string       `json:"kind"`
	Cluster string       `json:"cluster"`
	From    FactResource `json:"from"`
	// To is Kind/namespace/name, and Target where it is declared, if it is.
	To     string        `json:"to"`
	Target *FactResource `json:"target,omitempty"`
	// Missing is set when nothing deployed to the cluster provides To.
	Missing bool `json:"missing,omitempty"`
}

type FactContainer struct {
	Name     string   `json:"name"`
	Location Location `json:"location"`
	// Images are FactDependency.IDs of the image dependencies this container uses.
	Images []string `json:"images"`
}

type FactSecurity struct {
	DependencyID    string                `json:"dependency_id"`
	GHSA            string                `json:"ghsa,omitempty"`
	CVE             string                `json:"cve,omitempty"`
	Severity        string                `json:"severity,omitempty"`
	Summary         string                `json:"summary,omitempty"`
	URL             string                `json:"url,omitempty"`
	VulnerableRange string                `json:"vulnerable_range,omitempty"`
	CurrentVersion  string                `json:"current_version,omitempty"`
	TargetVersion   string                `json:"target_version,omitempty"`
	Indirect        bool                  `json:"indirect,omitempty"`
	ImportChains    [][]string            `json:"import_chains,omitempty"`
	Image           *security.ImageChange `json:"image,omitempty"`
	Error           string                `json:"error,omitempty"`
	// Location is where the remediation is declared (direct dep line, or the
	// go.mod/lockfile entry for an indirect one).
	Location Location `json:"location"`
}

// Facts collects the FactSet for the repository containing path. Every
// Location.File is relative to FactSet.Root.Dir (the git toplevel).
func Facts(ctx context.Context, path string, opts FactsOptions) (*FactSet, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if abs, err = filepath.EvalSymlinks(abs); err != nil {
		return nil, err
	}
	root, err := gitFactRoot(ctx, scanBaseDir(abs))
	if err != nil {
		return nil, err
	}
	paths, err := newFactPaths(root.Dir, scanBaseDir(abs))
	if err != nil {
		return nil, err
	}
	scan := opts.Scan
	scan.Flat, scan.IncludeIndirect = true, true
	export, err := Scan(ctx, abs, scan)
	if err != nil {
		return nil, err
	}
	facts := &FactSet{Version: FactsVersion, Root: root, Edges: export.Edges, Warnings: export.Warnings}
	if facts.Dependencies, err = factDependencies(export, paths); err != nil {
		return nil, err
	}
	if includesImageScanManagers(scan.Managers) {
		known := map[string]bool{}
		for _, dep := range facts.Dependencies {
			known[dep.ID] = true
		}
		if facts.Resources, err = factResources(abs, scan, known); err != nil {
			return nil, err
		}
	}
	if opts.References != nil {
		if facts.References, err = opts.References(ctx, root.Dir); err != nil {
			return nil, err
		}
	}
	if opts.Security {
		if facts.SecurityUpdates, err = factSecurity(ctx, abs, opts, facts.Dependencies, paths); err != nil {
			return nil, err
		}
	}
	if facts.Manifests, err = factManifests(root.Dir, factFiles(facts)); err != nil {
		return nil, err
	}
	return facts, nil
}

// factFiles is every file named by a location in the fact set.
func factFiles(facts *FactSet) map[string]bool {
	files := map[string]bool{}
	for _, dep := range facts.Dependencies {
		if dep.Location != nil {
			files[dep.Location.File] = true
		}
	}
	for _, resource := range facts.Resources {
		files[resource.Location.File] = true
		for _, container := range resource.Containers {
			files[container.Location.File] = true
		}
	}
	for _, reference := range facts.References {
		files[reference.From.Location.File] = true
		if reference.Target != nil {
			files[reference.Target.Location.File] = true
		}
	}
	for _, update := range facts.SecurityUpdates {
		files[update.Location.File] = true
	}
	return files
}
