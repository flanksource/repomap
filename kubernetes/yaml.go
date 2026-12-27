package kubernetes

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/goccy/go-yaml"
)

func IsYaml(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".yaml" || ext == ".yml"
}

// RawDocument is the source text of one document and its 1-based line range.
type RawDocument struct {
	Text      string
	StartLine int
	EndLine   int
}

// isDocumentSeparator reports whether line starts a new document. An indented
// "---" is content, such as a manifest embedded in a ConfigMap.
func isDocumentSeparator(line string) bool {
	rest, found := strings.CutPrefix(line, "---")
	if !found {
		return false
	}
	text := strings.TrimSpace(rest)
	return text == "" || (rest != strings.TrimLeft(rest, " \t") && strings.HasPrefix(text, "#"))
}

// SplitDocuments splits a YAML stream into its documents without parsing them.
func SplitDocuments(content string) []RawDocument {
	var boundaries []RawDocument
	lines := strings.Split(content, "\n")

	var currentDoc []string
	docStartLine := 1

	for i, line := range lines {
		lineNum := i + 1

		if isDocumentSeparator(line) {
			if len(currentDoc) > 0 {
				boundaries = append(boundaries, RawDocument{
					Text:      strings.Join(currentDoc, "\n"),
					StartLine: docStartLine,
					EndLine:   i,
				})
			}
			currentDoc = []string{}
			docStartLine = lineNum + 1
		} else {
			currentDoc = append(currentDoc, line)
		}
	}

	if len(currentDoc) > 0 {
		boundaries = append(boundaries, RawDocument{
			Text:      strings.Join(currentDoc, "\n"),
			StartLine: docStartLine,
			EndLine:   len(lines),
		})
	}

	return boundaries
}

// DocumentError is a document that is not valid YAML. StartLine is its first
// line in the file.
type DocumentError struct {
	StartLine int
	Err       error
}

func (e *DocumentError) Error() string {
	return fmt.Sprintf("document at line %d is not valid YAML: %v", e.StartLine, e.Err)
}

func (e *DocumentError) Unwrap() error { return e.Err }

// ParseYAMLDocuments returns every mapping document in content. Documents that
// are not valid YAML are joined into the error as DocumentErrors, alongside the
// documents that did parse. Empty documents and valid documents that are not
// mappings (such as a JSON patch list) are not resources and are left out.
func ParseYAMLDocuments(content string) ([]YAMLDocument, error) {
	boundaries := SplitDocuments(content)
	var documents []YAMLDocument
	var invalid []error

	for _, boundary := range boundaries {
		var doc map[string]interface{}
		err := yaml.Unmarshal([]byte(boundary.Text), &doc)
		if err != nil {
			var other any
			if yaml.Unmarshal([]byte(boundary.Text), &other) != nil {
				invalid = append(invalid, &DocumentError{StartLine: boundary.StartLine, Err: err})
			}
			continue
		}
		if doc == nil {
			continue
		}
		documents = append(documents, YAMLDocument{
			StartLine: boundary.StartLine,
			EndLine:   boundary.EndLine,
			Content:   doc,
		})
	}

	return documents, errors.Join(invalid...)
}

func IsKubernetesResource(doc map[string]interface{}) bool {
	_, hasAPIVersion := doc["apiVersion"]
	_, hasKind := doc["kind"]
	return hasAPIVersion && hasKind
}

func ExtractKubernetesRef(doc YAMLDocument) KubernetesRef {
	ref := KubernetesRef{
		StartLine: doc.StartLine,
		EndLine:   doc.EndLine,
	}

	if apiVersion, ok := doc.Content["apiVersion"].(string); ok {
		ref.APIVersion = apiVersion
	}
	if kind, ok := doc.Content["kind"].(string); ok {
		ref.Kind = kind
	}

	if metadata, ok := doc.Content["metadata"].(map[string]interface{}); ok {
		if namespace, ok := metadata["namespace"].(string); ok {
			ref.Namespace = namespace
		}
		if name, ok := metadata["name"].(string); ok {
			ref.Name = name
		}
		if labels, ok := metadata["labels"].(map[string]interface{}); ok {
			ref.Labels = make(map[string]string)
			for k, v := range labels {
				if strVal, ok := v.(string); ok {
					ref.Labels[k] = strVal
				}
			}
		}
		if annotations, ok := metadata["annotations"].(map[string]interface{}); ok {
			ref.Annotations = make(map[string]string)
			for k, v := range annotations {
				if strVal, ok := v.(string); ok {
					ref.Annotations[k] = strVal
				}
			}
		}
	}

	return ref
}

// ExtractKubernetesRefsFromContent returns the refs of every resource that
// parsed, together with the error describing the documents that did not.
func ExtractKubernetesRefsFromContent(content string) ([]KubernetesRef, error) {
	documents, err := ParseYAMLDocuments(content)

	var refs []KubernetesRef
	for _, doc := range documents {
		if !IsKubernetesResource(doc.Content) {
			continue
		}
		ref := ExtractKubernetesRef(doc)
		refs = append(refs, ref)
	}

	return refs, err
}
