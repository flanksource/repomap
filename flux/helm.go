package flux

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"sigs.k8s.io/yaml"
)

func (r *renderer) renderRelease(ctx context.Context, item workItem, component *Component) {
	release := item.object
	component.Namespace = firstNonEmpty(release.str("spec", "targetNamespace"), release.Namespace())
	chartArgs, err := r.chart(ctx, item, component)
	if err != nil {
		component.Error = err.Error()
		return
	}
	values, err := r.values(item)
	if err != nil {
		component.Error = err.Error()
		return
	}
	dir, err := os.MkdirTemp(r.work, "release-")
	if err != nil {
		component.Error = err.Error()
		return
	}
	if exception := r.config.exception(r.plane(item.home, release.kubeConfig()).name, component.ID); exception != nil {
		mergeValues(values, exception.Values)
		component.Changed = exception.Reason
	}
	data, err := yaml.Marshal(values)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "values.yaml"), data, 0o600)
	}
	if err != nil {
		component.Error = err.Error()
		return
	}
	args := append([]string{"template", releaseName(release)}, chartArgs...)
	args = append(args, "--namespace", component.Namespace, "--values", filepath.Join(dir, "values.yaml"), "--include-crds", "--skip-tests",
		// Every cluster serves it, but Helm only knows the APIs compiled into it.
		"--api-versions", "apiregistration.k8s.io/v1")
	if version := r.kubeVersion(item, release); version != "" {
		args = append(args, "--kube-version", version)
	}
	out, err := r.tools.run(ctx, command{tool: "helm", args: args, timeout: fetchTimeout})
	if err == nil {
		out, err = r.postRender(ctx, release, dir, out)
	}
	component.fill(out, err)
}

// maxReleaseName is Helm's limit on a release name.
const maxReleaseName = 53

// releaseName follows helm-controller: the target namespace prefixes the name
// when it is set, and a name over Helm's limit ends in a hash of the full one.
func releaseName(release Object) string {
	name := release.str("spec", "releaseName")
	if name == "" {
		name = release.Name()
		if target := release.str("spec", "targetNamespace"); target != "" {
			name = target + "-" + name
		}
	}
	if len(name) <= maxReleaseName {
		return name
	}
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(name)))[:12]
	return name[:maxReleaseName-len(hash)-1] + "-" + hash
}

func (r *renderer) kubeVersion(item workItem, release Object) string {
	name := r.plane(item.home, release.kubeConfig()).name
	for _, t := range r.config.Targets {
		if t.Name == name {
			version, _, _ := strings.Cut(t.Version, "-k3s")
			return version
		}
	}
	return ""
}

// chart returns the helm arguments selecting the chart of a HelmRelease.
func (r *renderer) chart(ctx context.Context, item workItem, component *Component) ([]string, error) {
	release := item.object
	if name := release.str("spec", "chartRef", "name"); name != "" {
		kind := release.str("spec", "chartRef", "kind")
		namespace := firstNonEmpty(release.str("spec", "chartRef", "namespace"), release.Namespace())
		source := findObject(item.home.objects, kind, namespace, name)
		if source == nil {
			return nil, fmt.Errorf("chartRef %s %s/%s is not declared on the cluster", kind, namespace, name)
		}
		if kind != "OCIRepository" {
			return nil, fmt.Errorf("chartRef of kind %s is not supported", kind)
		}
		component.Source = source.str("spec", "url")
		return versioned([]string{component.Source}, firstNonEmpty(source.str("spec", "ref", "tag"), source.str("spec", "ref", "semver"))), nil
	}

	spec := Object{"spec": release.get("spec", "chart", "spec")}
	name, version := spec.str("spec", "chart"), spec.str("spec", "version")
	kind := spec.str("spec", "sourceRef", "kind")
	source := spec.str("spec", "sourceRef", "name")
	namespace := firstNonEmpty(spec.str("spec", "sourceRef", "namespace"), release.Namespace())
	component.Source = strings.TrimSpace(name + " " + version)
	if kind == "GitRepository" {
		dir, err := r.sourceDir(ctx, item, kind, source, namespace)
		if err != nil {
			return nil, err
		}
		return []string{filepath.Join(dir, filepath.FromSlash(name))}, nil
	}
	repository := findObject(item.home.objects, kind, namespace, source)
	if repository == nil {
		return nil, fmt.Errorf("%s %s/%s is not declared on the cluster", kind, namespace, source)
	}
	url := strings.TrimSuffix(strings.TrimSpace(repository.str("spec", "url")), "/")
	if strings.HasPrefix(url, "oci://") {
		return versioned([]string{url + "/" + strings.TrimSpace(name)}, version), nil
	}
	return versioned([]string{strings.TrimSpace(name), "--repo", url}, version), nil
}

// versioned adds a version constraint. Flux and Helm both read an empty one as
// the latest stable chart.
func versioned(args []string, version string) []string {
	if version == "" {
		return args
	}
	return append(args, "--version", version)
}

// values merges valuesFrom in order and then the inline values over them.
func (r *renderer) values(item workItem) (map[string]any, error) {
	release := item.object
	merged := map[string]any{}
	references, _ := release.get("spec", "valuesFrom").([]any)
	for _, entry := range references {
		reference, _ := entry.(map[string]any)
		ref := Object(reference)
		kind, name := ref.str("kind"), ref.str("name")
		key := firstNonEmpty(ref.str("valuesKey"), "values.yaml")
		optional, _ := reference["optional"].(bool)
		source := findObject(item.home.objects, kind, release.Namespace(), name)
		content, found := dataValue(source, key)
		if !found {
			if optional {
				continue
			}
			return nil, fmt.Errorf("valuesFrom %s %s/%s has no key %s in the repository", kind, release.Namespace(), name, key)
		}
		if target := ref.str("targetPath"); target != "" {
			setPath(merged, strings.Split(target, "."), content)
			continue
		}
		if content == placeholder {
			r.notices = append(r.notices, fmt.Sprintf("%s: values from %s %s are encrypted, so the chart is rendered without them", release.ID(), kind, name))
			continue
		}
		var values map[string]any
		if err := yaml.Unmarshal([]byte(content), &values); err != nil {
			return nil, fmt.Errorf("valuesFrom %s %s/%s key %s: %w", kind, release.Namespace(), name, key, err)
		}
		mergeValues(merged, values)
	}
	if inline, ok := release.get("spec", "values").(map[string]any); ok {
		mergeValues(merged, cloneValue(inline).(map[string]any))
	}
	return merged, nil
}

func dataValue(source Object, key string) (string, bool) {
	if source == nil {
		return "", false
	}
	if value, ok := source.get("stringData", key).(string); ok {
		return value, true
	}
	value, ok := source.get("data", key).(string)
	if ok && source.Kind() == "Secret" {
		decoded, err := base64.StdEncoding.DecodeString(value)
		return string(decoded), err == nil
	}
	return value, ok
}

func setPath(values map[string]any, path []string, value any) {
	for _, key := range path[:len(path)-1] {
		next, ok := values[key].(map[string]any)
		if !ok {
			next = map[string]any{}
			values[key] = next
		}
		values = next
	}
	values[path[len(path)-1]] = value
}

func mergeValues(into, from map[string]any) {
	for key, value := range from {
		source, isMap := value.(map[string]any)
		if existing, ok := into[key].(map[string]any); ok && isMap {
			mergeValues(existing, source)
			continue
		}
		into[key] = value
	}
}

// postRender applies the release's Kustomize post-renderers in order.
func (r *renderer) postRender(ctx context.Context, release Object, dir, manifests string) (string, error) {
	renderers, _ := release.get("spec", "postRenderers").([]any)
	for i, entry := range renderers {
		renderer, _ := entry.(map[string]any)
		kustomize, ok := renderer["kustomize"].(map[string]any)
		if !ok {
			return "", fmt.Errorf("postRenderers[%d] is not a kustomize renderer", i)
		}
		kustomization := map[string]any{"apiVersion": "kustomize.config.k8s.io/v1beta1", "kind": "Kustomization", "resources": []string{"rendered.yaml"}}
		for key, value := range kustomize {
			kustomization[key] = value
		}
		data, err := yaml.Marshal(kustomization)
		if err != nil {
			return "", err
		}
		stage := filepath.Join(dir, fmt.Sprintf("post-%d", i))
		if err := writeFile(filepath.Join(stage, "kustomization.yaml"), data); err != nil {
			return "", err
		}
		if err := writeFile(filepath.Join(stage, "rendered.yaml"), []byte(manifests)); err != nil {
			return "", err
		}
		if manifests, err = r.tools.run(ctx, command{tool: "kubectl", args: []string{"kustomize", stage}}); err != nil {
			return "", fmt.Errorf("postRenderers[%d]: %w", i, err)
		}
	}
	return manifests, nil
}
