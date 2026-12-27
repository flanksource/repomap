package flux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

// Component is one thing that applies objects to a cluster: a root directory, a
// Flux Kustomization or a HelmRelease.
type Component struct {
	ID string `json:"id"`
	// Source is the directory or chart the objects came from.
	Source string `json:"source,omitempty"`
	// Namespace is where objects without one are created.
	Namespace string   `json:"namespace,omitempty"`
	Objects   []Object `json:"-"`
	// Skipped is the reason of the exception that left this component out.
	Skipped string `json:"skipped,omitempty"`
	// Changed is the reason of the exception that changed this release's values.
	Changed string `json:"changed,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Rendering is everything Flux would apply to one target.
type Rendering struct {
	Target     string       `json:"target"`
	Components []*Component `json:"components"`
	Notices    []string     `json:"notices,omitempty"`
}

// plane is one cluster during rendering: the host, or a cluster reached through
// a kubeConfig Secret.
type plane struct {
	name       string // target name, empty when no target is configured for it
	kubeConfig string
	components []*Component
	objects    []Object
	seen       map[string]declaration
}

type renderer struct {
	config  Config
	tools   *Tools
	host    Target
	repo    string // redacted copy of the repository
	work    string // scratch space
	planes  map[string]*plane
	order   []*plane
	sources map[string]string // fetched external sources
	notices []string
}

// declaration is a Flux object and the component that applies it.
type declaration struct {
	object Object
	by     string
}

// workItem is a Flux object found on home that still has to be rendered.
type workItem struct {
	home   *plane
	object Object
	by     string // component that applies the object
}

// Render renders the host target and everything it deploys to other clusters,
// from repo at revision (the working tree when empty). The result has one entry
// per configured target reached from host.
func Render(ctx context.Context, tools *Tools, config Config, repo, revision string, host Target) (map[string]*Rendering, error) {
	work, err := os.MkdirTemp("", "repomap-flux-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(work) }()
	r := &renderer{
		config: config, tools: tools, host: host, work: work,
		repo: filepath.Join(work, "repo"), planes: map[string]*plane{}, sources: map[string]string{},
	}
	if err := checkout(ctx, repo, revision, r.repo); err != nil {
		return nil, fmt.Errorf("copy repository: %w", err)
	}
	if r.notices, err = redactTree(r.repo); err != nil {
		return nil, fmt.Errorf("redact secrets: %w", err)
	}
	if err := r.run(ctx); err != nil {
		return nil, err
	}

	renderings := map[string]*Rendering{}
	for _, p := range r.order {
		if p.name != "" {
			renderings[p.name] = &Rendering{Target: p.name, Components: p.components, Notices: r.notices}
		}
	}
	for _, t := range config.Targets {
		if t.Parent == host.Name && renderings[t.Name] == nil {
			return nil, fmt.Errorf("target %s: nothing on %s deploys through kubeConfig %q", t.Name, host.Name, t.KubeConfig)
		}
	}
	return renderings, nil
}

func (r *renderer) run(ctx context.Context) error {
	host := r.plane(nil, "")
	var kustomizations, releases []workItem
	add := func(p *plane, component *Component) {
		p.components = append(p.components, component)
		p.objects = append(p.objects, component.Objects...)
		for _, object := range component.Objects {
			switch {
			case object.isFlux("Kustomization"):
				kustomizations = append(kustomizations, workItem{p, object, component.ID})
			case object.isFlux("HelmRelease"):
				releases = append(releases, workItem{p, object, component.ID})
			}
		}
	}

	for _, root := range r.host.Roots {
		add(host, r.renderRoot(ctx, root))
	}
	// A HelmRelease can take its source and values from any Kustomization, so all
	// Kustomizations known so far are rendered before the next HelmRelease.
	for len(kustomizations) > 0 || len(releases) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		var item workItem
		var build func(context.Context, workItem, *Component)
		if len(kustomizations) > 0 {
			item, kustomizations, build = kustomizations[0], kustomizations[1:], r.renderKustomization
		} else {
			item, releases, build = releases[0], releases[1:], r.renderRelease
		}
		destination := r.plane(item.home, item.object.kubeConfig())
		id := item.object.ID()
		first, declared := destination.seen[id]
		if declared && reflect.DeepEqual(first.object["spec"], item.object["spec"]) {
			continue
		}
		destination.seen[id] = declaration{item.object, item.by}
		component := &Component{ID: id}
		if exception := r.config.exception(destination.name, id); exception != nil && exception.Values == nil {
			component.Skipped = exception.Reason
		} else {
			build(ctx, item, component)
			if declared {
				component.Error = strings.TrimSpace(fmt.Sprintf("%s\n%s and %s both declare %s, with different specs, so each overwrites the other", component.Error, first.by, item.by, id))
			}
		}
		add(destination, component)
	}
	return nil
}

// plane returns the cluster a Flux object on home applies to.
func (r *renderer) plane(home *plane, kubeConfig string) *plane {
	if kubeConfig == "" && home != nil {
		return home
	}
	if p, ok := r.planes[kubeConfig]; ok {
		return p
	}
	p := &plane{kubeConfig: kubeConfig, seen: map[string]declaration{}}
	if kubeConfig == "" {
		p.name = r.host.Name
	} else {
		for _, t := range r.config.Targets {
			if t.Parent == r.host.Name && t.KubeConfig == kubeConfig {
				p.name = t.Name
			}
		}
		if p.name == "" {
			r.notices = append(r.notices, fmt.Sprintf("%s deploys through kubeConfig %q, which no target is configured for", r.host.Name, kubeConfig))
		}
	}
	r.planes[kubeConfig] = p
	r.order = append(r.order, p)
	return p
}

func (r *renderer) renderRoot(ctx context.Context, root string) *Component {
	component := &Component{ID: "Root//" + root, Source: root}
	out, err := r.tools.run(ctx, command{tool: "kubectl", args: []string{"kustomize", filepath.Join(r.repo, root)}})
	component.fill(out, err)
	return component
}

func (c *Component) fill(manifests string, err error) {
	if err != nil {
		c.Error = err.Error()
		return
	}
	objects, err := ParseObjects(manifests)
	if err != nil {
		c.Error = err.Error()
	}
	for _, object := range objects {
		c.Objects = append(c.Objects, redact(object))
	}
}

func (r *renderer) renderKustomization(ctx context.Context, item workItem, component *Component) {
	object := item.object
	kind, name := object.str("spec", "sourceRef", "kind"), object.str("spec", "sourceRef", "name")
	namespace := firstNonEmpty(object.str("spec", "sourceRef", "namespace"), object.Namespace())
	if exception := r.config.exception(r.plane(item.home, object.kubeConfig()).name, kind+"/"+namespace+"/"+name); exception != nil {
		component.Skipped = exception.Reason
		return
	}
	root, err := r.sourceDir(ctx, item, kind, name, namespace)
	if err != nil {
		component.Error = err.Error()
		return
	}
	component.Source = path.Clean(object.str("spec", "path"))
	component.Namespace = object.str("spec", "targetNamespace")
	dir := filepath.Join(root, filepath.FromSlash(component.Source))
	if _, err := os.Stat(dir); err != nil {
		component.Error = fmt.Sprintf("path %s does not exist in %s", component.Source, name)
		return
	}
	data, err := MarshalObjects([]Object{object})
	if err != nil {
		component.Error = err.Error()
		return
	}
	file := filepath.Join(r.work, "kustomization.yaml")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		component.Error = err.Error()
		return
	}
	out, err := r.tools.run(ctx, command{tool: "flux", args: []string{
		"build", "kustomization", object.Name(), "--namespace", object.Namespace(),
		"--path", dir, "--kustomization-file", file, "--dry-run",
	}})
	component.fill(strings.TrimPrefix(out, "\ufeff"), err)
}

// sourceDir returns a directory holding the content of a Flux source.
func (r *renderer) sourceDir(ctx context.Context, item workItem, kind, name, namespace string) (string, error) {
	if namespace == "" {
		namespace = item.object.Namespace()
	}
	if kind == "GitRepository" && name == r.config.Source {
		return r.repo, nil
	}
	source := findObject(item.home.objects, kind, namespace, name)
	if source == nil {
		return "", fmt.Errorf("%s %s/%s is not declared on the cluster", kind, namespace, name)
	}
	url := source.str("spec", "url")
	ref := firstNonEmpty(source.str("spec", "ref", "commit"), source.str("spec", "ref", "tag"), source.str("spec", "ref", "branch"))
	key := kind + "|" + url + "|" + ref
	if dir, ok := r.sources[key]; ok {
		return dir, nil
	}
	dir := filepath.Join(r.work, fmt.Sprintf("source-%d", len(r.sources)))
	var err error
	switch kind {
	case "GitRepository":
		// Without the caller's credentials or SSH keys, a private source fails here
		// as it does in CI.
		args := []string{"-c", "credential.helper=", "-c", "core.sshCommand=false", "clone", "--quiet", "--depth", "1"}
		if ref != "" {
			args = append(args, "--branch", ref)
		}
		_, err = git(ctx, r.work, append(args, "--", strings.TrimSpace(url), dir)...)
	case "OCIRepository":
		_, err = r.tools.run(ctx, command{tool: "helm", args: []string{"pull", url, "--version", ref, "--untar", "--untardir", dir}})
	default:
		err = fmt.Errorf("sources of kind %s are not supported", kind)
	}
	if err != nil {
		return "", fmt.Errorf("fetch %s %s/%s: %w", kind, namespace, name, err)
	}
	r.sources[key] = dir
	return dir, nil
}

func findObject(objects []Object, kind, namespace, name string) Object {
	for _, object := range objects {
		if object.Kind() == kind && object.Name() == name && object.Namespace() == namespace {
			return object
		}
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// fetchTimeout covers a chart download from a slow registry.
const fetchTimeout = 3 * time.Minute

// Failed joins the errors of components that could not be rendered.
func (r *Rendering) Failed() error {
	var errs []error
	for _, component := range r.Components {
		if component.Error != "" {
			errs = append(errs, fmt.Errorf("%s: %s: %s", r.Target, component.ID, component.Error))
		}
	}
	return errors.Join(errs...)
}
