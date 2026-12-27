package flux

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/flanksource/repomap/kubernetes"
	"sigs.k8s.io/yaml"
)

// Object is one decoded Kubernetes manifest.
type Object map[string]any

func (o Object) str(path ...string) string {
	s, _ := o.get(path...).(string)
	return s
}

func (o Object) get(path ...string) any {
	var current any = map[string]any(o)
	for _, key := range path {
		m, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = m[key]
	}
	return current
}

func (o Object) Kind() string      { return o.str("kind") }
func (o Object) Name() string      { return o.str("metadata", "name") }
func (o Object) Namespace() string { return o.str("metadata", "namespace") }

// ID is Kind/namespace/name, the form exceptions match on.
func (o Object) ID() string { return o.Kind() + "/" + o.Namespace() + "/" + o.Name() }

func (o Object) group() string {
	group, _, found := strings.Cut(o.str("apiVersion"), "/")
	if !found {
		return ""
	}
	return group
}

func (o Object) isFlux(kind string) bool {
	return o.Kind() == kind && strings.HasSuffix(o.group(), ".toolkit.fluxcd.io")
}

// kubeConfig is the Secret holding the kubeconfig of the cluster a Flux object
// applies to, empty for the cluster the object is on.
func (o Object) kubeConfig() string { return o.str("spec", "kubeConfig", "secretRef", "name") }

func (o Object) clone() Object { return cloneValue(map[string]any(o)).(map[string]any) }

func cloneValue(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, value := range v {
			out[key] = cloneValue(value)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = cloneValue(v[i])
		}
		return out
	}
	return v
}

// ParseObjects decodes a multi-document manifest, expanding Lists.
func ParseObjects(content string) ([]Object, error) {
	var objects []Object
	var errs []error
	for _, doc := range kubernetes.SplitDocuments(content) {
		var object Object
		if err := yaml.Unmarshal([]byte(doc.Text), &object); err != nil {
			errs = append(errs, fmt.Errorf("document at line %d: %w", doc.StartLine, err))
			continue
		}
		if len(object) == 0 {
			continue
		}
		if items, ok := object["items"].([]any); ok && strings.HasSuffix(object.Kind(), "List") {
			for _, item := range items {
				if m, ok := item.(map[string]any); ok {
					objects = append(objects, m)
				}
			}
			continue
		}
		objects = append(objects, object)
	}
	return objects, errors.Join(errs...)
}

// MarshalObjects renders objects as a multi-document manifest.
func MarshalObjects(objects []Object) ([]byte, error) {
	var out bytes.Buffer
	for _, object := range objects {
		data, err := yaml.Marshal(object)
		if err != nil {
			return nil, fmt.Errorf("encode %s: %w", object.ID(), err)
		}
		out.WriteString("---\n")
		out.Write(data)
	}
	return out.Bytes(), nil
}
