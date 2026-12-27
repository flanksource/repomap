package flux

import (
	"slices"
	"strings"

	"github.com/flanksource/commons/logger"
	"github.com/flanksource/repomap/kubernetes"
)

const (
	RefRoutesTo   = "k8s.routes_to"
	RefSelects    = "k8s.selects"
	RefUsesConfig = "k8s.uses_config"
	RefDependsOn  = "flux.depends_on"
	RefUsesSource = "flux.uses_source"
)

// Reference is one object naming another on the same cluster. It carries names
// only, never the content of a Secret.
type Reference struct {
	From      string // Kind/namespace/name
	To        string // Kind/namespace/name, or the selector when nothing matches it
	Kind      string
	Component string
	Missing   bool
}

// References lists what the objects of a rendering refer to. A reference is
// missing when nothing rendered for the target provides it.
func References(rendering *Rendering) []Reference {
	provided := map[string]bool{}
	var workloads []Object
	effective := map[*Component][]Object{}
	for _, component := range rendering.Components {
		for _, object := range component.Objects {
			if object.Namespace() == "" && component.Namespace != "" {
				object = object.clone()
				setPath(object, []string{"metadata", "namespace"}, component.Namespace)
			}
			effective[component] = append(effective[component], object)
			provided[object.ID()] = true
			if object.Kind() == "Certificate" && object.group() == "cert-manager.io" {
				provided["Secret/"+object.Namespace()+"/"+object.str("spec", "secretName")] = true
			}
			if podSpec(object) != nil {
				workloads = append(workloads, object)
			}
		}
	}

	var references []Reference
	seen := map[Reference]bool{}
	for _, component := range rendering.Components {
		for _, object := range effective[component] {
			add := func(kind, to string, missing bool) {
				reference := Reference{From: object.ID(), To: to, Kind: kind, Component: component.ID, Missing: missing}
				if !seen[reference] {
					seen[reference] = true
					references = append(references, reference)
				}
			}
			named := func(kind, targetKind, namespace, name string) {
				if name != "" {
					to := targetKind + "/" + firstNonEmpty(namespace, object.Namespace()) + "/" + name
					add(kind, to, !provided[to])
				}
			}
			podReferences(object, named)
			routeReferences(object, named)
			fluxReferences(object, named)
			serviceReferences(object, workloads, add)
		}
	}
	return references
}

// Declaration is where an object is written in the repository.
type Declaration struct {
	File string
	Ref  kubernetes.KubernetesRef
}

// LocatedReference is a Reference with the declarations of both ends. From is
// the HelmRelease for an object a chart generates. To is nil for an object no
// file declares, and for a Secret, whose file is not for publishing.
type LocatedReference struct {
	Reference
	From Declaration
	To   *Declaration
}

// LocateReferences finds the references of renderings of repo in its files.
func LocateReferences(repo string, renderings map[string]*Rendering) (map[string][]LocatedReference, error) {
	index, err := newFileIndex(repo)
	if err != nil {
		return nil, err
	}
	out := map[string][]LocatedReference{}
	for name, rendering := range renderings {
		sources := map[string]string{}
		for _, component := range rendering.Components {
			sources[component.ID] = component.Source
		}
		for _, reference := range References(rendering) {
			source := sources[reference.Component]
			var from *fileLocation
			if !strings.HasPrefix(reference.Component, "HelmRelease/") {
				from = index.find(reference.From, source)
			}
			if from == nil {
				from = index.find(reference.Component, "")
			}
			if from == nil {
				if reference.Missing {
					logger.Warnf("%s: %s needs %s, which nothing provides, but it is not declared in a file", name, reference.From, reference.To)
				}
				continue
			}
			located := LocatedReference{Reference: reference, From: Declaration{from.file, from.ref}}
			if !reference.Missing && !strings.HasPrefix(reference.To, "Secret/") {
				if to := index.find(reference.To, source); to != nil {
					located.To = &Declaration{to.file, to.ref}
				}
			}
			out[name] = append(out[name], located)
		}
	}
	return out, nil
}

type addNamed func(kind, targetKind, namespace, name string)

func podSpec(object Object) Object {
	path, ok := map[string][]string{
		"Pod": {"spec"}, "Deployment": {"spec", "template", "spec"}, "StatefulSet": {"spec", "template", "spec"},
		"DaemonSet": {"spec", "template", "spec"}, "ReplicaSet": {"spec", "template", "spec"}, "Job": {"spec", "template", "spec"},
		"CronJob": {"spec", "jobTemplate", "spec", "template", "spec"},
	}[object.Kind()]
	if !ok {
		return nil
	}
	spec, _ := object.get(path...).(map[string]any)
	return spec
}

func podReferences(object Object, named addNamed) {
	spec := podSpec(object)
	if spec == nil {
		return
	}
	if account := spec.str("serviceAccountName"); account != "default" {
		named(RefUsesConfig, "ServiceAccount", "", account)
	}
	uses := func(source Object, key, targetKind, nameKey string) {
		reference := Object(asMap(source[key]))
		if optional, _ := reference["optional"].(bool); !optional {
			named(RefUsesConfig, targetKind, "", reference.str(nameKey))
		}
	}
	for _, secret := range items(spec["imagePullSecrets"]) {
		named(RefUsesConfig, "Secret", "", secret.str("name"))
	}
	for _, volume := range items(spec["volumes"]) {
		uses(volume, "secret", "Secret", "secretName")
		uses(volume, "configMap", "ConfigMap", "name")
		uses(volume, "persistentVolumeClaim", "PersistentVolumeClaim", "claimName")
		for _, source := range items(volume.get("projected", "sources")) {
			uses(source, "secret", "Secret", "name")
			uses(source, "configMap", "ConfigMap", "name")
		}
	}
	for _, container := range slices.Concat(items(spec["initContainers"]), items(spec["containers"])) {
		for _, source := range items(container["envFrom"]) {
			uses(source, "secretRef", "Secret", "name")
			uses(source, "configMapRef", "ConfigMap", "name")
		}
		for _, variable := range items(container["env"]) {
			from := Object(asMap(variable["valueFrom"]))
			uses(from, "secretKeyRef", "Secret", "name")
			uses(from, "configMapKeyRef", "ConfigMap", "name")
		}
	}
}

func routeReferences(object Object, named addNamed) {
	switch {
	case object.group() == "gateway.networking.k8s.io" && strings.HasSuffix(object.Kind(), "Route"):
		for _, rule := range items(object.get("spec", "rules")) {
			for _, backend := range items(rule["backendRefs"]) {
				if backend.str("group") == "" {
					named(RefRoutesTo, firstNonEmpty(backend.str("kind"), "Service"), backend.str("namespace"), backend.str("name"))
				}
			}
		}
	case object.Kind() == "Ingress" && object.group() == "networking.k8s.io":
		named(RefRoutesTo, "Service", "", object.str("spec", "defaultBackend", "service", "name"))
		for _, rule := range items(object.get("spec", "rules")) {
			for _, path := range items(rule.get("http", "paths")) {
				named(RefRoutesTo, "Service", "", path.str("backend", "service", "name"))
			}
		}
	}
}

func fluxReferences(object Object, named addNamed) {
	if !object.isFlux("Kustomization") && !object.isFlux("HelmRelease") {
		return
	}
	for _, dependency := range items(object.get("spec", "dependsOn")) {
		named(RefDependsOn, object.Kind(), dependency.str("namespace"), dependency.str("name"))
	}
	for _, path := range [][]string{{"spec", "sourceRef"}, {"spec", "chartRef"}, {"spec", "chart", "spec", "sourceRef"}} {
		source := Object(asMap(object.get(path...)))
		named(RefUsesSource, source.str("kind"), source.str("namespace"), source.str("name"))
	}
	for _, values := range items(object.get("spec", "valuesFrom")) {
		if optional, _ := values["optional"].(bool); !optional {
			named(RefUsesConfig, values.str("kind"), "", values.str("name"))
		}
	}
}

func serviceReferences(object Object, workloads []Object, add func(kind, to string, missing bool)) {
	selector := asMap(object.get("spec", "selector"))
	// kube-system pods come from the distribution, so no manifest has them.
	if object.Kind() != "Service" || object.group() != "" || len(selector) == 0 || object.Namespace() == "kube-system" {
		return
	}
	found := false
	for _, workload := range workloads {
		labels := asMap(workload.get("spec", "template", "metadata", "labels"))
		if workload.Kind() == "Pod" {
			labels = asMap(workload.get("metadata", "labels"))
		}
		if workload.Namespace() == object.Namespace() && matches(labels, selector) {
			found = true
			add(RefSelects, workload.ID(), false)
		}
	}
	if !found {
		var terms []string
		for _, key := range sortedKeys(selector) {
			value, _ := selector[key].(string)
			terms = append(terms, key+"="+value)
		}
		add(RefSelects, "pods with "+strings.Join(terms, ",")+" in "+object.Namespace(), true)
	}
}

func matches(labels, selector map[string]any) bool {
	for key, value := range selector {
		if labels[key] != value {
			return false
		}
	}
	return true
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func items(v any) []Object {
	list, _ := v.([]any)
	var out []Object
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}
