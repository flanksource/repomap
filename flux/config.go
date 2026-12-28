// Package flux works out what Flux would apply to each cluster from a GitOps
// repository, and checks it against a throwaway cluster.
package flux

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Config is the `flux:` section of the repository's repomap config.
type Config struct {
	// Source names the Flux GitRepository that is this repository.
	Source     string            `json:"source,omitempty" yaml:"source,omitempty"`
	Targets    []Target          `json:"targets,omitempty" yaml:"targets,omitempty"`
	Exceptions []Exception       `json:"exceptions,omitempty" yaml:"exceptions,omitempty"`
	Tools      map[string]string `json:"tools,omitempty" yaml:"tools,omitempty"`
}

// Target is one cluster Flux applies to. A host target starts from Roots. A
// child target is what its Parent deploys through the KubeConfig Secret.
type Target struct {
	Name       string   `json:"name" yaml:"name"`
	Roots      []string `json:"roots,omitempty" yaml:"roots,omitempty"`
	Parent     string   `json:"parent,omitempty" yaml:"parent,omitempty"`
	KubeConfig string   `json:"kubeConfig,omitempty" yaml:"kubeConfig,omitempty"`
	// Cluster is what to dry-run against: kube-apiserver (the default), which runs
	// it and etcd as local processes, or a whole kind or k3d cluster in Docker.
	Cluster string `json:"cluster,omitempty" yaml:"cluster,omitempty"`
	// Version is the Kubernetes version, such as v1.33.6 or v1.33.6-k3s1.
	Version string `json:"version" yaml:"version"`
	// K3sConfig is a k3s config.yaml in the repository to start k3d with. A
	// kube-apiserver uses only its kube-apiserver-arg.
	K3sConfig string `json:"k3sConfig,omitempty" yaml:"k3sConfig,omitempty"`
	// CRDs are definitions installed on the cluster by something other than Flux:
	// URLs, repository paths, or the ID of a HelmRelease of any target rendered
	// with this one, such as HelmRelease/apps/crds.
	CRDs []string `json:"crds,omitempty" yaml:"crds,omitempty"`
	// Namespaces exist on the cluster without being declared in the repository.
	Namespaces []string `json:"namespaces,omitempty" yaml:"namespaces,omitempty"`
}

const (
	ClusterAPIServer = "kube-apiserver"
	ClusterKind      = "kind"
	ClusterK3d       = "k3d"
)

func (t Target) provider() string { return firstNonEmpty(t.Cluster, ClusterAPIServer) }

// Exception leaves out what cannot be checked. Match is Kind/namespace/name and
// may use globs. It names a single object, a component, or a Flux source; the
// last two leave out what they deploy, while their own manifest is still checked.
type Exception struct {
	Target string `json:"target,omitempty" yaml:"target,omitempty"`
	Match  string `json:"match" yaml:"match"`
	Reason string `json:"reason" yaml:"reason"`
	// Values keeps a HelmRelease in, rendered with these on top of its own, for a
	// chart that needs a live cluster to render as configured.
	Values map[string]any `json:"values,omitempty" yaml:"values,omitempty"`
}

var releaseVersion = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

func (c Config) Validate() error {
	var errs []error
	if len(c.Targets) == 0 {
		return errors.New("no flux.targets are configured in the repomap config")
	}
	if c.Source == "" {
		errs = append(errs, errors.New("flux.source must name the GitRepository that is this repository"))
	}
	hosts := map[string]bool{}
	names := map[string]bool{}
	for _, t := range c.Targets {
		if t.Name == "" || names[t.Name] {
			errs = append(errs, fmt.Errorf("flux target name %q is empty or repeated", t.Name))
		}
		names[t.Name] = true
		hosts[t.Name] = t.Parent == ""
	}
	for _, t := range c.Targets {
		if !slices.Contains([]string{ClusterAPIServer, ClusterKind, ClusterK3d}, t.provider()) {
			errs = append(errs, fmt.Errorf("flux target %s: cluster is %q, expected kube-apiserver, kind or k3d", t.Name, t.Cluster))
		}
		if t.Version == "" {
			errs = append(errs, fmt.Errorf("flux target %s: version is required", t.Name))
		} else if t.provider() == ClusterAPIServer && !releaseVersion.MatchString(t.Version) {
			errs = append(errs, fmt.Errorf("flux target %s: invalid Kubernetes version %q", t.Name, t.Version))
		}
		if t.K3sConfig != "" && t.provider() == ClusterKind {
			errs = append(errs, fmt.Errorf("flux target %s: k3sConfig does not apply to a kind cluster", t.Name))
		}
		switch {
		case t.Parent == "" && len(t.Roots) == 0:
			errs = append(errs, fmt.Errorf("flux target %s: set roots, or parent and kubeConfig", t.Name))
		case t.Parent != "" && (t.KubeConfig == "" || !hosts[t.Parent]):
			errs = append(errs, fmt.Errorf("flux target %s: parent %q must be a target with roots, and kubeConfig is required", t.Name, t.Parent))
		}
	}
	for _, e := range c.Exceptions {
		if e.Reason == "" {
			errs = append(errs, fmt.Errorf("flux exception %s needs a reason", e.Match))
		}
		if _, err := path.Match(e.Match, ""); err != nil || strings.Count(e.Match, "/") != 2 {
			errs = append(errs, fmt.Errorf("flux exception %q must be Kind/namespace/name", e.Match))
		}
		if e.Values != nil && !strings.HasPrefix(e.Match, "HelmRelease/") {
			errs = append(errs, fmt.Errorf("flux exception %s sets values, which only a HelmRelease has", e.Match))
		}
		if e.Target != "" && !names[e.Target] {
			errs = append(errs, fmt.Errorf("flux exception %s names unknown target %q", e.Match, e.Target))
		}
	}
	return errors.Join(errs...)
}

func (c Config) Target(name string) (Target, error) {
	var names []string
	for _, t := range c.Targets {
		if t.Name == name {
			return t, nil
		}
		names = append(names, t.Name)
	}
	return Target{}, fmt.Errorf("unknown flux target %q, expected one of %s", name, strings.Join(names, ", "))
}

func (c Config) exception(target, id string) *Exception {
	for i, e := range c.Exceptions {
		if matched, _ := path.Match(e.Match, id); matched && (e.Target == "" || e.Target == target) {
			return &c.Exceptions[i]
		}
	}
	return nil
}
