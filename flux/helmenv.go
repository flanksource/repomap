package flux

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
)

// helmEnv keeps Helm away from the caller's repositories and registry logins,
// so charts are fetched anonymously and render the same on every machine.
//
// Both registry configs name a host nobody uses: with an empty one, Helm looks
// for a login in the system keychain instead.
func (t *Tools) helmEnv() (map[string]string, error) {
	home := filepath.Join(t.cache, "helm-home")
	registry, docker := filepath.Join(home, "config", "registry.json"), filepath.Join(home, "docker")
	// A user name with no password.
	anonymous := base64.StdEncoding.EncodeToString([]byte("anonymous:"))
	logins := fmt.Sprintf(`{"auths":{"registry.invalid":{"auth":%q}}}`, anonymous)
	for _, file := range []string{registry, filepath.Join(docker, "config.json")} {
		if _, err := os.Stat(file); err == nil {
			continue
		}
		if err := writeFile(file, []byte(logins)); err != nil {
			return nil, err
		}
	}
	return map[string]string{
		"HELM_CACHE_HOME":        filepath.Join(home, "cache"),
		"HELM_CONFIG_HOME":       filepath.Join(home, "config"),
		"HELM_DATA_HOME":         filepath.Join(home, "data"),
		"HELM_REPOSITORY_CACHE":  filepath.Join(home, "cache", "repository"),
		"HELM_REPOSITORY_CONFIG": filepath.Join(home, "config", "repositories.yaml"),
		"HELM_REGISTRY_CONFIG":   registry,
		"HELM_CONTENT_CACHE":     filepath.Join(home, "cache", "content"),
		"DOCKER_CONFIG":          docker,
	}, nil
}
