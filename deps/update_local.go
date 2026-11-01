package deps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/build"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/mod/modfile"
)

// UpdateSource is the source a dependency is switched to: its published
// release or a local checkout. The empty value keeps the current source.
type UpdateSource string

const (
	UpdateSourceKeep   UpdateSource = ""
	UpdateSourceLocal  UpdateSource = "local"
	UpdateSourceRemote UpdateSource = "remote"
)

func ParseUpdateSource(value string) (UpdateSource, error) {
	switch source := UpdateSource(strings.TrimSpace(value)); source {
	case UpdateSourceKeep, UpdateSourceLocal, UpdateSourceRemote:
		return source, nil
	default:
		return "", fmt.Errorf("--source must be local or remote, got %q", value)
	}
}

type localSourceKind string

const (
	localSourceNPMLink       localSourceKind = "link"
	localSourceNPMFile       localSourceKind = "file"
	localSourceGoWorkUse     localSourceKind = "go.work"
	localSourceGoReplace     localSourceKind = "replace"
	localSourceGoWorkReplace localSourceKind = "go.work replace"
)

// localSource is a dependency resolved from a checkout on disk instead of its
// published release.
type localSource struct {
	Kind localSourceKind
	// Path is the absolute checkout (or tarball) the dependency resolves to.
	Path string
	// Spec is the reference exactly as written in File.
	Spec string
	// File is the absolute manifest holding the link: package.json, go.mod or go.work.
	File string
	// Version is the checkout's own package.json version (npm only).
	Version string
}

func (l localSource) label() string {
	switch l.Kind {
	case localSourceGoWorkUse:
		return "go.work " + l.Spec
	case localSourceGoReplace, localSourceGoWorkReplace:
		return string(l.Kind) + " => " + l.Spec
	default:
		return l.Spec
	}
}

// envOverride is a package a tool swaps for a local checkout through an
// environment variable, outside any manifest repomap edits.
type envOverride struct {
	Package string
	Env     string
	Path    string
}

func (o envOverride) label() string { return "$" + o.Env + "=" + o.Path }

// envOverrides lists the tools that redirect a declared package to a local
// checkout through the environment. facet writes FACET_PACKAGE_PATH into its
// generated .facet/package.json, so the declared version is not what runs.
var envOverrides = []envOverride{
	{Package: "@flanksource/facet", Env: "FACET_PACKAGE_PATH"},
}

func envOverrideFor(packageName string) *envOverride {
	for _, override := range envOverrides {
		if override.Package != packageName {
			continue
		}
		if path := strings.TrimSpace(os.Getenv(override.Env)); path != "" {
			override.Path = path
			return &override
		}
	}
	return nil
}

func isLocalPackageSpec(spec string) bool {
	return spec != "" && !strings.HasPrefix(spec, "workspace:") && isLocalRef(spec)
}

// npmLocalSource resolves a file:/link:/portal:/path spec against the manifest
// directory and confirms the target is the package the manifest names.
func npmLocalSource(manifest, name, spec string) (*localSource, error) {
	kind, raw := localSourceNPMFile, spec
	for prefix, k := range map[string]localSourceKind{"link:": localSourceNPMLink, "portal:": localSourceNPMLink, "file:": localSourceNPMFile} {
		if strings.HasPrefix(spec, prefix) {
			kind, raw = k, strings.TrimPrefix(spec, prefix)
		}
	}
	path := raw
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(manifest), path)
	}
	path = filepath.Clean(path)
	local := &localSource{Kind: kind, Path: path, Spec: spec, File: manifest}
	info, err := os.Stat(path)
	if err != nil {
		return local, fmt.Errorf("%s: %s points at %s: %w", name, spec, path, err)
	}
	if !info.IsDir() {
		return local, nil
	}
	pkg, err := readLocalPackageJSON(path)
	if err != nil {
		return local, fmt.Errorf("%s: %s: %w", name, spec, err)
	}
	if pkg.Name != name {
		return local, fmt.Errorf("%s: %s is package %q, not %q", name, spec, pkg.Name, name)
	}
	local.Version = pkg.Version
	return local, nil
}

type localPackageJSON struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func readLocalPackageJSON(dir string) (localPackageJSON, error) {
	var pkg localPackageJSON
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return pkg, err
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return pkg, fmt.Errorf("%s: %w", filepath.Join(dir, "package.json"), err)
	}
	return pkg, nil
}

// goWorkspace is the go.work governing a module directory, with each use entry
// mapped to the module it provides.
type goWorkspace struct {
	File string
	Work *modfile.WorkFile
	// Uses maps module path to its use entry, path as written.
	Uses map[string]string
}

// findGoWorkspace locates the go.work the go command would use for dir: GOWORK
// when set ("off" disables workspaces), otherwise the nearest go.work above dir.
func findGoWorkspace(dir string) (*goWorkspace, error) {
	file := strings.TrimSpace(os.Getenv("GOWORK"))
	if file == "off" {
		return nil, nil
	}
	if file == "" {
		for d := dir; ; d = filepath.Dir(d) {
			candidate := filepath.Join(d, "go.work")
			if _, err := os.Stat(candidate); err == nil {
				file = candidate
				break
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			if filepath.Dir(d) == d {
				return nil, nil
			}
		}
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	work, err := modfile.ParseWork(file, data, nil)
	if err != nil {
		return nil, err
	}
	ws := &goWorkspace{File: file, Work: work, Uses: map[string]string{}}
	for _, use := range work.Use {
		mod, err := loadGoModFile(ws.resolve(use.Path))
		if err != nil {
			return nil, fmt.Errorf("%s use %s: %w", file, use.Path, err)
		}
		if mod.Module == nil {
			return nil, fmt.Errorf("%s use %s: missing module directive", file, use.Path)
		}
		ws.Uses[mod.Module.Mod.Path] = use.Path
	}
	return ws, nil
}

// spec writes dir as a use path in the style the go.work already follows:
// absolute when its existing entries outside the workspace are absolute.
func (w *goWorkspace) spec(dir string) string {
	absolute, relative := 0, 0
	for _, use := range w.Work.Use {
		switch {
		case filepath.IsAbs(use.Path):
			absolute++
		case strings.HasPrefix(use.Path, ".."):
			relative++
		}
	}
	if absolute > relative {
		return filepath.Clean(dir)
	}
	return localRelPath(filepath.Dir(w.File), dir)
}

func (w *goWorkspace) resolve(path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(filepath.Dir(w.File), path)
}

// goLocalSource reports where a required module resolves locally, in the order
// the go command applies them: a workspace module, a go.work replace, then a
// go.mod replace.
func goLocalSource(goMod string, file *modfile.File, ws *goWorkspace, mod, version string) *localSource {
	if ws != nil {
		if use, ok := ws.Uses[mod]; ok {
			return &localSource{Kind: localSourceGoWorkUse, Path: ws.resolve(use), Spec: use, File: ws.File}
		}
		for _, rep := range ws.Work.Replace {
			if rep.Old.Path == mod && (rep.Old.Version == "" || rep.Old.Version == version) && isLocalRef(rep.New.Path) {
				return &localSource{Kind: localSourceGoWorkReplace, Path: ws.resolve(rep.New.Path), Spec: rep.New.Path, File: ws.File}
			}
		}
	}
	if rep := goReplaceFor(file, mod, version); rep != nil && isLocalRef(rep.New.Path) {
		path := rep.New.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(goMod), path)
		}
		return &localSource{Kind: localSourceGoReplace, Path: filepath.Clean(path), Spec: rep.New.Path, File: goMod}
	}
	return nil
}

// eligibleForLocalSwitch reports whether a remote dependency can be pointed at
// a local checkout. Aliases, catalogs and Git sources keep their own grammar.
func (c UpdateCandidate) eligibleForLocalSwitch() bool {
	if c.local != nil || c.override != nil || c.git != nil || c.alias != nil || c.catalog != nil || c.discoveryError != "" {
		return false
	}
	return c.Manager == ManagerGo || c.Manager == ManagerNPM || c.Manager == ManagerPNPM
}

// DefaultLocalRoot is the root sibling checkouts live under: the first GOPATH
// entry's src directory.
func DefaultLocalRoot() string {
	return filepath.Join(filepath.SplitList(build.Default.GOPATH)[0], "src")
}

// discoverLocalCheckout finds the checkout a remote dependency would switch to,
// laid out as <root>/<host>/<owner>/<repo>[/<subdir>].
func discoverLocalCheckout(ctx context.Context, runner CommandRunner, root string, c UpdateCandidate) (*localSource, error) {
	if root == "" {
		root = DefaultLocalRoot()
	}
	if c.Manager == ManagerGo {
		return discoverGoCheckout(root, c)
	}
	return discoverNPMCheckout(ctx, runner, root, c)
}

var goMajorSuffix = regexp.MustCompile(`/v[0-9]+$`)

func discoverGoCheckout(root string, c UpdateCandidate) (*localSource, error) {
	tried := []string{filepath.Join(root, filepath.FromSlash(c.Name))}
	if goMajorSuffix.MatchString(c.Name) {
		tried = append(tried, filepath.Join(root, filepath.FromSlash(goMajorSuffix.ReplaceAllString(c.Name, ""))))
	}
	for _, dir := range tried {
		mod, err := loadGoModFile(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", dir, err)
		}
		if mod.Module == nil || mod.Module.Mod.Path != c.Name {
			continue
		}
		ws, err := findGoWorkspace(c.Dir)
		if err != nil {
			return nil, err
		}
		if ws != nil {
			return &localSource{Kind: localSourceGoWorkUse, Path: dir, Spec: ws.spec(dir), File: ws.File}, nil
		}
		goMod := filepath.Join(c.Dir, "go.mod")
		return &localSource{Kind: localSourceGoReplace, Path: dir, Spec: localRelPath(c.Dir, dir), File: goMod}, nil
	}
	return nil, fmt.Errorf("%s: no local checkout with module %s at %s", c.Name, c.Name, strings.Join(tried, " or "))
}

func discoverNPMCheckout(ctx context.Context, runner CommandRunner, root string, c UpdateCandidate) (*localSource, error) {
	cmd := Command{Dir: c.Dir, Name: string(c.Manager), Args: []string{"view", c.packageName(), "repository", "--json"}}
	result, err := runner.Run(ctx, cmd)
	if err != nil {
		return nil, fmt.Errorf("%s", commandFailure(cmd, result, err))
	}
	repoPath, subdir, err := parseNPMRepository(result.Stdout)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", c.packageName(), err)
	}
	dir := filepath.Join(root, filepath.FromSlash(repoPath), filepath.FromSlash(subdir))
	pkg, err := readLocalPackageJSON(dir)
	if err != nil {
		return nil, fmt.Errorf("%s: no local checkout at %s: %w", c.packageName(), dir, err)
	}
	if pkg.Name != c.packageName() {
		return nil, fmt.Errorf("%s: %s is package %q", c.packageName(), dir, pkg.Name)
	}
	kind, prefix := localSourceNPMLink, "link:"
	if c.Manager == ManagerNPM {
		kind, prefix = localSourceNPMFile, "file:"
	}
	return &localSource{Kind: kind, Path: dir, Spec: prefix + localRelPath(c.Dir, dir), File: filepath.Join(c.Dir, "package.json"), Version: pkg.Version}, nil
}

var npmRepositoryURL = regexp.MustCompile(`^(?:git\+)?(?:(?:https?|ssh|git)://)?(?:[^@/]+@)?([^/:]+)[/:]([^/]+)/([^/#]+?)(?:\.git)?(?:#.*)?/?$`)

// parseNPMRepository turns `npm view <pkg> repository --json` into the
// host/owner/repo checkout path and the package's directory within it.
func parseNPMRepository(stdout string) (repoPath, subdir string, err error) {
	stdout = strings.TrimSpace(stdout)
	if stdout == "" {
		return "", "", fmt.Errorf("package declares no repository")
	}
	var repo struct {
		URL       string `json:"url"`
		Directory string `json:"directory"`
	}
	if err := json.Unmarshal([]byte(stdout), &repo); err != nil {
		if err := json.Unmarshal([]byte(stdout), &repo.URL); err != nil {
			return "", "", fmt.Errorf("unexpected repository JSON %q", stdout)
		}
	}
	url := repo.URL
	if shorthand, ok := strings.CutPrefix(url, "github:"); ok {
		url = "github.com/" + shorthand
	} else if !strings.Contains(url, ":") && strings.Count(url, "/") == 1 {
		url = "github.com/" + url
	}
	match := npmRepositoryURL.FindStringSubmatch(url)
	if match == nil {
		return "", "", fmt.Errorf("cannot map repository %q to a checkout", repo.URL)
	}
	return strings.Join(match[1:4], "/"), strings.Trim(repo.Directory, "/"), nil
}

// localRelPath writes target relative to base in the form both go.mod/go.work
// and package.json accept: ./x or ../x.
func localRelPath(base, target string) string {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return filepath.ToSlash(target)
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return rel
	}
	return "./" + rel
}
