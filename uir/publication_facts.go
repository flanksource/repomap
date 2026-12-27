package uir

import (
	"errors"
	"fmt"

	"github.com/flanksource/repomap/deps"
)

func (b *builder) addDependencies(dependencies []deps.FactDependency) error {
	for _, dep := range dependencies {
		if dep.ID == "" || dep.Name == "" {
			return fmt.Errorf("dependency %+v needs an id and a name", dep)
		}
		if dep.Location == nil && dep.Direct {
			return fmt.Errorf("direct dependency %s has no declaration location", dep.ID)
		}
		s := &symbol{loc: dep.Location, label: dep.Version, props: dependencyProps(dep)}
		kind := dependencyKind(dep.Manager)
		packagePath := dep.Project
		if dep.Location != nil {
			packagePath = packageOf(dep.Location.File)
		}
		if packagePath == "" {
			packagePath = "."
		}
		s.identity = b.identity(kind, dep.Name, packagePath, dep.ID)
		if kind == KindPackage {
			s.measures = map[string]int64{MetricAdvisor: b.advisors[dep.ID]}
		}
		if err := b.add(s); err != nil {
			return err
		}
		b.deps[dep.ID] = s
		if dep.Manager == deps.ManagerGo && dep.Location != nil {
			b.relate(relation{kind: RelProvides, source: s, reference: dep.Name, resolution: "unresolved", host: s})
		}
	}
	return nil
}

func dependencyProps(dep deps.FactDependency) map[string]any {
	props := map[string]any{}
	setString(props, "manager", string(dep.Manager))
	setString(props, "version", dep.Version)
	setString(props, "scope", dep.Scope)
	setString(props, "project", dep.Project)
	if dependencyKind(dep.Manager) == KindPackage {
		props["direct"] = dep.Direct
		props["dev"] = dep.Dev
	}
	return props
}

func setString(props map[string]any, key, value string) {
	if value != "" {
		props[key] = value
	}
}

func (b *builder) addSecurity(updates []deps.FactSecurity) error {
	for _, update := range updates {
		dep, found := b.deps[update.DependencyID]
		switch {
		case !found:
			return fmt.Errorf("security update references unknown dependency %q", update.DependencyID)
		case update.Error != "":
			return fmt.Errorf("security update for %s failed: %s", update.DependencyID, update.Error)
		case update.GHSA == "" && update.CVE == "":
			return fmt.Errorf("security update for %s has neither a GHSA nor a CVE", update.DependencyID)
		case update.Location.File == "":
			return fmt.Errorf("security update %s for %s has no location", advisoryName(update), update.DependencyID)
		}
		location := update.Location
		s := &symbol{loc: &location, label: advisoryName(update), props: advisoryProps(update)}
		s.identity = b.identity(KindAdvisory, advisoryName(update), packageOf(location.File), update.DependencyID)
		if err := b.add(s); err != nil {
			return err
		}
		dep.referenced = true
		b.relate(relation{kind: RelAffects, source: s, target: dep, resolution: "static", host: s})
	}
	return nil
}

func advisoryName(update deps.FactSecurity) string {
	if update.GHSA != "" {
		return update.GHSA
	}
	return update.CVE
}

func advisoryProps(update deps.FactSecurity) map[string]any {
	props := map[string]any{"indirect": update.Indirect}
	for key, value := range map[string]string{
		"ghsa": update.GHSA, "cve": update.CVE, "severity": update.Severity, "summary": update.Summary, "url": update.URL,
		"vulnerable_range": update.VulnerableRange, "current_version": update.CurrentVersion, "target_version": update.TargetVersion,
	} {
		setString(props, key, value)
	}
	if len(update.ImportChains) > 0 {
		props["import_chains"] = update.ImportChains
	}
	return props
}

func (b *builder) addResources(resources []deps.FactResource) error {
	for _, resource := range resources {
		owner, err := b.resource(resource)
		if err != nil {
			return err
		}
		if err := b.addContainers(owner, resource.Containers); err != nil {
			return err
		}
	}
	return nil
}

// resource publishes the object once, however many facts name it.
func (b *builder) resource(resource deps.FactResource) (*symbol, error) {
	ref, location := resource.Ref, resource.Location
	if ref.Name == "" || location.File == "" {
		return nil, fmt.Errorf("kubernetes resource %s/%s needs a name and a location", ref.Kind, ref.Name)
	}
	key := fmt.Sprintf("%s:%d", location.File, location.StartLine)
	if existing, found := b.resources[key]; found {
		return existing, nil
	}
	owner := &symbol{loc: &location, label: ref.Kind, props: resourceProps(ref.APIVersion, ref.Kind, ref.Namespace, ref.Name)}
	owner.identity = b.identity(KindResource, ref.Name, packageOf(location.File), fmt.Sprintf("%s|%s|%s|%s", ref.APIVersion, ref.Kind, ref.Namespace, key))
	b.resources[key] = owner
	return owner, b.add(owner)
}

// addReferences publishes what each object names. One that is provided, but not
// by a manifest in the repository, such as a chart's Service, is dynamic.
func (b *builder) addReferences(references []deps.FactReference) error {
	for _, reference := range references {
		source, err := b.resource(reference.From)
		if err != nil {
			return err
		}
		r := relation{kind: reference.Kind, source: source, reference: reference.To, resolution: "dynamic", host: source,
			props: map[string]any{"cluster": reference.Cluster, "to": reference.To}}
		switch {
		case reference.Missing:
			r.resolution = "unresolved"
		case reference.Target != nil:
			if r.target, err = b.resource(*reference.Target); err != nil {
				return err
			}
			r.resolution = "static"
		}
		b.relate(r)
	}
	return nil
}

func resourceProps(apiVersion, kind, namespace, name string) map[string]any {
	props := map[string]any{}
	setString(props, "api_version", apiVersion)
	setString(props, "kind", kind)
	setString(props, "namespace", namespace)
	setString(props, "name", name)
	return props
}

func (b *builder) addContainers(owner *symbol, containers []deps.FactContainer) error {
	for _, container := range containers {
		location := container.Location
		if container.Name == "" || location.File == "" {
			return fmt.Errorf("container of %s needs a name and a location", owner.identity.Name)
		}
		s := &symbol{loc: &location}
		s.identity = b.identity(KindContainer, container.Name, packageOf(location.File), fmt.Sprintf("%s:%d", location.File, location.StartLine))
		s.identity.OwnerID = owner.id
		if err := b.add(s); err != nil {
			return err
		}
		b.relate(relation{kind: RelContains, source: owner, target: s, resolution: "static", host: owner})
		for _, imageID := range container.Images {
			image, found := b.deps[imageID]
			if !found {
				return fmt.Errorf("container %s of %s uses unknown image dependency %q", container.Name, owner.identity.Name, imageID)
			}
			image.referenced = true
			b.relate(relation{kind: RelUsesImage, source: s, target: image, resolution: "static", host: s})
		}
	}
	return nil
}

// addEdges publishes dep.requires edges. The evidence of an edge is the declaration of its source,
// or of its target when only the target is located; an edge between two unlocated dependencies has
// no source evidence and is omitted.
func (b *builder) addEdges(edges []deps.Edge) error {
	seen := map[[2]string]bool{}
	for _, edge := range edges {
		from, fromFound := b.deps[edge.From]
		to, toFound := b.deps[edge.To]
		if !fromFound || !toFound {
			return fmt.Errorf("edge %q -> %q references an unknown dependency", edge.From, edge.To)
		}
		if seen[[2]string{edge.From, edge.To}] {
			continue
		}
		seen[[2]string{edge.From, edge.To}] = true
		host := from
		if from.loc == nil {
			host = to
		}
		if host.loc == nil {
			continue
		}
		from.referenced, to.referenced = true, true
		b.relate(relation{kind: RelRequires, source: from, target: to, resolution: "static", host: host})
	}
	return nil
}

func verifyManifests(manifests []deps.FactManifest, sources map[string][]byte) error {
	paths := make(map[string]bool, len(manifests))
	for _, manifest := range manifests {
		source, found := sources[manifest.Path]
		switch {
		case manifest.Path == "":
			return errors.New("manifest without a path")
		case paths[manifest.Path]:
			return fmt.Errorf("manifest %s is listed twice", manifest.Path)
		case !found:
			return fmt.Errorf("source of manifest %s was not provided", manifest.Path)
		case hashHex(source) != manifest.SHA256:
			return fmt.Errorf("manifest %s changed since the facts were collected: sha256 %s, facts recorded %s", manifest.Path, hashHex(source), manifest.SHA256)
		}
		paths[manifest.Path] = true
	}
	return nil
}
