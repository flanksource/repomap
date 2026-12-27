package flux

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/flanksource/repomap/kubernetes"
)

const placeholder = "placeholder"

// typedPlaceholders are Secret keys the API server validates the content of.
var typedPlaceholders = map[string]string{
	".dockerconfigjson": `{"auths":{}}`,
	".dockercfg":        `{}`,
}

func isEncrypted(v any) bool {
	s, ok := v.(string)
	return ok && strings.HasPrefix(s, "ENC[")
}

// redact returns object without its SOPS metadata and with every encrypted
// value replaced by a placeholder of the right shape. Nothing is decrypted.
func redact(object Object) Object {
	out := object.clone()
	delete(out, "sops")
	if data, ok := out["data"].(map[string]any); ok && out.Kind() == "Secret" {
		for key, value := range data {
			if isEncrypted(value) {
				text := placeholder
				if typed, ok := typedPlaceholders[key]; ok {
					text = typed
				}
				data[key] = base64.StdEncoding.EncodeToString([]byte(text))
			}
		}
	}
	if data, ok := out["stringData"].(map[string]any); ok {
		for key, value := range data {
			if typed, ok := typedPlaceholders[key]; ok && isEncrypted(value) {
				data[key] = typed
			}
		}
	}
	return redactValue(map[string]any(out)).(map[string]any)
}

func redactValue(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for key := range v {
			v[key] = redactValue(v[key])
		}
	case []any:
		for i := range v {
			v[i] = redactValue(v[i])
		}
	case string:
		if isEncrypted(v) {
			return placeholder
		}
	}
	return v
}

// redactTree redacts every SOPS file under dir in place, which must be a copy
// of the repository. A document whose kind is itself encrypted cannot be
// identified, so it is removed and returned as a notice.
func redactTree(dir string) ([]string, error) {
	var notices []string
	err := walkYAML(dir, func(file string, content []byte) error {
		if !strings.Contains(string(content), "\nsops:") {
			return nil
		}
		objects, err := ParseObjects(string(content))
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		var kept []Object
		for _, object := range objects {
			if isEncrypted(object["kind"]) || isEncrypted(object["apiVersion"]) {
				notices = append(notices, fmt.Sprintf("%s: a document encrypts its own kind, so it is not checked", file))
				continue
			}
			kept = append(kept, redact(object))
		}
		data, err := MarshalObjects(kept)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, file), data, 0o600)
	})
	return notices, err
}

// PlainSecret is a Secret committed with readable data.
type PlainSecret struct {
	File      string   `json:"file" pretty:"label=File"`
	Line      int      `json:"line" pretty:"label=Line"`
	Namespace string   `json:"namespace,omitempty" pretty:"label=Namespace"`
	Name      string   `json:"name" pretty:"label=Name"`
	Keys      []string `json:"keys" pretty:"label=Keys"`
}

// PlainSecrets lists the Secrets under dir that hold data and are not encrypted
// with SOPS. Only key names are returned, never values.
func PlainSecrets(dir string) ([]PlainSecret, error) {
	var found []PlainSecret
	err := walkYAML(dir, func(file string, content []byte) error {
		if !strings.Contains(string(content), "Secret") {
			return nil
		}
		for _, doc := range kubernetes.SplitDocuments(string(content)) {
			objects, err := ParseObjects(doc.Text)
			if err != nil {
				continue
			}
			for _, object := range objects {
				if object.Kind() != "Secret" || object.str("apiVersion") != "v1" || object["sops"] != nil {
					continue
				}
				var keys []string
				for _, field := range []string{"data", "stringData"} {
					values, _ := object[field].(map[string]any)
					for _, key := range sortedKeys(values) {
						if !isEncrypted(values[key]) {
							keys = append(keys, key)
						}
					}
				}
				if len(keys) > 0 {
					found = append(found, PlainSecret{File: file, Line: doc.StartLine, Namespace: object.Namespace(), Name: object.Name(), Keys: keys})
				}
			}
		}
		return nil
	})
	return found, err
}
