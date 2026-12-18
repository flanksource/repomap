package changeclass

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/goccy/go-yaml"

	"github.com/flanksource/repomap"
)

// ProjectRules reads the `changes.rules` list of the repomap configuration at the git root of dir: the
// first of repomap.ConfigAliases (repomap.yaml, .gavel.yaml, …) that sets it. A repository with none
// has no project rules.
func ProjectRules(dir string) (Rules, error) {
	root := repomap.FindGitRoot(dir)
	if root == "" {
		return nil, fmt.Errorf("find the git repository root of %s", dir)
	}
	for _, name := range repomap.ConfigAliases {
		path := filepath.Join(root, name)
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		var config struct {
			Changes struct {
				Rules Rules `yaml:"rules"`
			} `yaml:"changes"`
		}
		if err := yaml.Unmarshal(data, &config); err != nil {
			return nil, fmt.Errorf("parse changes.rules in %s: %w", path, err)
		}
		if len(config.Changes.Rules) > 0 {
			return config.Changes.Rules, nil
		}
	}
	return nil, nil
}
