package flux

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/clicky"
	"github.com/flanksource/commons/xdg"
	"github.com/flanksource/deps"
	"github.com/gofrs/flock"
)

// toolVersions pins every external tool, except kube-apiserver, whose version is
// the target's. The flux.tools config overrides them.
var toolVersions = map[string]string{
	"etcd":    "v3.6.18",
	"flux":    "v2.7.5",
	"helm":    "v3.21.3",
	"kubectl": "v1.37.1",
	"kind":    "v0.33.0",
	"k3d":     "v5.9.0",
}

// Tools installs pinned tools on first use and runs them by absolute path, so
// nothing on the caller's PATH affects a result.
type Tools struct {
	versions map[string]string
	cache    string
}

func NewTools(overrides map[string]string) (*Tools, error) {
	versions := maps.Clone(toolVersions)
	for name, version := range overrides {
		if _, known := versions[name]; !known {
			return nil, fmt.Errorf("flux.tools: unknown tool %q, expected one of %s", name, strings.Join(slices.Sorted(maps.Keys(versions)), ", "))
		}
		versions[name] = version
	}
	cache, err := xdg.CacheDir("repomap", "tools")
	if err != nil {
		return nil, err
	}
	return &Tools{versions: versions, cache: cache}, nil
}

func cachedBinary(file string) (string, error) {
	info, err := os.Lstat(file)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("expected a regular executable at %s", file)
	}
	return file, nil
}

func (t *Tools) path(ctx context.Context, name, version string) (string, error) {
	if _, ok := toolVersions[name]; !ok && name != ClusterAPIServer {
		return "", fmt.Errorf("unknown tool %q", name)
	}
	if !releaseVersion.MatchString(version) {
		return "", fmt.Errorf("invalid %s version %q", name, version)
	}
	dir := t.cache
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	// Reject symlinks at every level below the configured cache root.
	for _, part := range []string{name, version, runtime.GOOS + "-" + runtime.GOARCH} {
		dir = filepath.Join(dir, part)
		if err := os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		if info, err := os.Lstat(dir); err != nil {
			return "", err
		} else if !info.IsDir() {
			return "", fmt.Errorf("expected a tool cache directory at %s", dir)
		}
	}
	binary := filepath.Join(dir, name)
	if file, err := cachedBinary(binary); !errors.Is(err, os.ErrNotExist) {
		return file, err
	}
	lock := flock.New(dir + ".lock")
	defer func() { _ = lock.Close() }()
	if locked, err := lock.TryLockContext(ctx, 200*time.Millisecond); err != nil {
		return "", fmt.Errorf("lock %s: %w", dir, err)
	} else if !locked {
		return "", fmt.Errorf("lock %s: not acquired", dir)
	}
	if file, err := cachedBinary(binary); !errors.Is(err, os.ErrNotExist) {
		return file, err
	}
	// Install beside the final path and rename, so an interrupted download never
	// leaves a partial binary behind.
	stage, err := os.MkdirTemp(dir, ".install-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if _, err := deps.InstallWithContext(ctx, name, version, deps.WithBinDir(stage), deps.WithCacheDir(filepath.Join(t.cache, "downloads")), deps.WithForce(true)); err != nil {
		return "", fmt.Errorf("install %s %s: %w", name, version, err)
	}
	if err := os.Rename(filepath.Join(stage, name), binary); err != nil {
		return "", fmt.Errorf("install %s %s: %w", name, version, err)
	}
	return cachedBinary(binary)
}

type command struct {
	tool    string
	args    []string
	dir     string
	stdin   string
	timeout time.Duration
}

// toolError is a tool that ran and failed. Stderr is what it reported.
type toolError struct {
	Command string
	Stderr  string
	Err     error
}

func (e *toolError) Error() string {
	if e.Stderr == "" {
		return fmt.Sprintf("%s: %v", e.Command, e.Err)
	}
	return e.Command + ": " + e.Stderr
}

func (e *toolError) Unwrap() error { return e.Err }

func (t *Tools) run(ctx context.Context, c command) (string, error) {
	binary, err := t.path(ctx, c.tool, t.versions[c.tool])
	if err != nil {
		return "", err
	}
	var env map[string]string
	if c.tool == "helm" {
		if env, err = t.helmEnv(); err != nil {
			return "", err
		}
	}
	return execute(ctx, binary, c, env)
}

func execute(ctx context.Context, binary string, c command, env map[string]string) (string, error) {
	if c.timeout == 0 {
		c.timeout = 5 * time.Minute
	}
	process := clicky.Exec(binary, c.args...).WithoutShell().WithContext(ctx).WithTimeout(c.timeout).WithEnv(env)
	if c.dir != "" {
		process = process.WithCwd(c.dir)
	}
	if c.stdin != "" {
		process = process.WithStdin(strings.NewReader(c.stdin))
	}
	result := process.Run().Result()
	if !result.IsOk() {
		cause := result.Error
		if cause == nil {
			cause = fmt.Errorf("exit code %d", result.ExitCode)
		}
		return result.Stdout, &toolError{Command: c.tool + " " + strings.Join(c.args, " "), Stderr: strings.TrimSpace(result.Stderr), Err: cause}
	}
	return result.Stdout, nil
}
