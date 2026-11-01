package deps

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Masterminds/semver/v3"
	"github.com/flanksource/repomap/deps/internal/npm"
	"github.com/goccy/go-yaml"
)

func securityCurrentVersion(ctx context.Context, candidate UpdateCandidate, runner CommandRunner) (string, error) {
	if candidate.git != nil {
		return "", fmt.Errorf("%s: Git sources require manual security remediation", candidate.Name)
	}
	if candidate.Manager == ManagerGo {
		result, err := runner.Run(ctx, Command{Dir: candidate.Dir, Name: "go", Args: []string{"list", "-m", "-json", candidate.Name}, Env: []string{"GOFLAGS=-mod=readonly", "GOWORK=off"}})
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w: %s", candidate.Name, err, result.Stderr)
		}
		var module struct {
			Version string
			Replace json.RawMessage
		}
		if err := json.Unmarshal([]byte(result.Stdout), &module); err != nil {
			return "", err
		}
		if len(module.Replace) != 0 && string(module.Replace) != "null" {
			return "", fmt.Errorf("%s: replaced Go modules require manual remediation", candidate.Name)
		}
		return exactSecurityVersion(module.Version)
	}
	return nodeSecurityVersion(candidate)
}

func exactSecurityVersion(version string) (string, error) {
	if _, err := semver.StrictNewVersion(strings.TrimPrefix(version, "v")); err != nil {
		return "", fmt.Errorf("cannot verify exact resolved version %q: %w", version, err)
	}
	return version, nil
}

func nodeSecurityVersion(candidate UpdateCandidate) (string, error) {
	root := candidate.Dir
	if candidate.Manager == ManagerNPM {
		workspace, err := npm.Find(candidate.Dir)
		if err != nil {
			return "", err
		}
		if workspace != nil {
			root = workspace.Root
		}
	}
	lock := "npm-shrinkwrap.json"
	if candidate.Manager == ManagerPNPM {
		lock = "pnpm-lock.yaml"
		if candidate.workspace != nil {
			root = candidate.workspace.Root
		}
	}
	data, err := os.ReadFile(filepath.Join(root, lock))
	if os.IsNotExist(err) && candidate.Manager == ManagerNPM {
		data, err = os.ReadFile(filepath.Join(root, "package-lock.json"))
	}
	if os.IsNotExist(err) {
		return "", fmt.Errorf("%s: missing lockfile in %s; generate and track the %s lockfile before security updates", candidate.Name, root, candidate.Manager)
	}
	if err != nil {
		return "", err
	}
	if candidate.Manager == ManagerPNPM {
		return pnpmSecurityVersion(candidate, root, data)
	}
	var parsed packageLock
	if err := json.Unmarshal(data, &parsed); err != nil {
		return "", err
	}
	if len(parsed.Packages) > 0 {
		importer, err := filepath.Rel(root, candidate.Dir)
		if err != nil {
			return "", err
		}
		if importer == "." {
			importer = ""
		}
		importer = filepath.ToSlash(importer)
		if importer != "" {
			if _, ok := parsed.Packages[importer]; !ok {
				return "", fmt.Errorf("%s: npm workspace importer %q is missing", candidate.Name, importer)
			}
		}
		_, item, ok := findPackageLockChild(importer, candidate.Name, parsed.Packages)
		if !ok || item.Link {
			return "", fmt.Errorf("%s: missing or local npm lock entry", candidate.Name)
		}
		return exactSecurityVersion(item.Version)
	}
	var item packageLockV1Item
	if err := json.Unmarshal(parsed.Dependencies[candidate.Name], &item); err != nil {
		return "", err
	}
	return exactSecurityVersion(item.Version)
}

func pnpmSecurityVersion(candidate UpdateCandidate, root string, data []byte) (string, error) {
	var parsed map[string]any
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, candidate.Dir)
	if err != nil {
		return "", err
	}
	importer := asMap(asMap(parsed["importers"])[filepath.ToSlash(rel)])
	if len(asMap(parsed["importers"])) == 0 && rel == "." {
		importer = parsed
	}
	value := asMap(importer[candidate.Scope])[candidate.Name]
	var version string
	switch item := value.(type) {
	case string:
		version = item
	case map[string]any:
		version = stringValue(item["version"])
	}
	_, version = pnpmResolvedReference(candidate.packageName(), version)
	return exactSecurityVersion(stripPNPMPeerSuffix(version))
}
