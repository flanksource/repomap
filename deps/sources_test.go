package deps

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepositoryURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/acme/api":                        "https://github.com/acme/api",
		"https://github.com/acme/api.git":                    "https://github.com/acme/api",
		"git+https://github.com/acme/api.git#readme":         "https://github.com/acme/api",
		"git+ssh://git@github.com/acme/api.git":              "https://github.com/acme/api",
		"git://github.com/acme/api.git":                      "https://github.com/acme/api",
		"git@github.com:acme/api.git":                        "https://github.com/acme/api",
		"https://user:secret@github.com/acme/api":            "https://github.com/acme/api",
		"https://www.github.com/acme/api":                    "https://github.com/acme/api",
		"https://github.com/acme/api/tree/main/charts/thing": "https://github.com/acme/api",
		"github.com/acme/api/v2":                             "https://github.com/acme/api",
		"github:acme/api":                                    "https://github.com/acme/api",
		"acme/api":                                           "https://github.com/acme/api",
		"https://gitlab.com/group/sub/api.git":               "https://gitlab.com/group/sub/api",
		"https://github.com/acme":                            "",
		"https://acme.example.com":                           "",
		"":                                                   "",
	} {
		if got := repositoryURL(raw); got != want {
			t.Errorf("repositoryURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

// failingCache answers every lookup with a failure that says nothing about whether the thing exists.
type failingCache struct{ memCache }

func (failingCache) ImageConfig(context.Context, string) (ImageConfig, error) {
	return ImageConfig{}, errors.New("429 too many requests")
}

func resolveOne(t *testing.T, cache RemoteCache, node *Node) []Warning {
	t.Helper()
	root := NewNode(node.Manager, "root", "")
	root.Source = "go.mod"
	root.Children = []*Node{node}
	node.Depth = 1
	node.Direct = true
	node.Location = &Location{}
	return resolveSources(context.Background(), []*Node{root}, remoteDepsFromCache(cache))
}

func sourceNode(manager Manager, name, version, source string) *Node {
	node := NewNode(manager, name, version)
	node.Source = source
	return node
}

func checkoutWith(t *testing.T, file, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSourceOfPackages(t *testing.T) {
	cache := &memCache{blobs: map[string][]byte{
		"https://registry.npmjs.org/@acme%2fui/latest":       []byte(`{"repository":{"type":"git","url":"git+https://github.com/acme/ui.git"}}`),
		"https://registry.npmjs.org/plain/latest":            []byte(`{"repository":"acme/plain"}`),
		"https://registry.npmjs.org/silent/latest":           []byte(`{}`),
		"https://registry.npmjs.org/private/latest":          []byte(`{"repository":{"url":"git+https://git.example.com/team/private.git"}}`),
		"https://gitlab.com/team/sub/api/client/v2?go-get=1": []byte(`<meta name="go-import" content="gitlab.com/team/sub/api git https://gitlab.com/team/sub/api.git">`),
		"https://go.example.com/lib/sub?go-get=1": []byte(`<html><head>
			<meta name="go-import" content="other.example.com git https://github.com/acme/other">
			<meta content="go.example.com/lib git https://github.com/acme/lib" name="go-import"></head>`),
		"https://hosted.example.com/x/net?go-get=1": []byte(`<meta name="go-import" content="hosted.example.com/x/net git https://git.example.com/net">`),
	}}
	alias := sourceNode(ManagerNPM, "ui", "1.0.0", "https://registry.npmjs.org/@acme/ui/-/ui-1.0.0.tgz")
	alias.PackageName = "@acme/ui"

	for name, test := range map[string]struct {
		node *Node
		want string
	}{
		"go on github":              {sourceNode(ManagerGo, "github.com/acme/api/v2/client", "v2.0.0", ""), "https://github.com/acme/api"},
		"go vanity path":            {sourceNode(ManagerGo, "go.example.com/lib/sub", "v1.0.0", ""), "https://github.com/acme/lib"},
		"go on another host":        {sourceNode(ManagerGo, "hosted.example.com/x/net", "v1.0.0", ""), "https://git.example.com/net"},
		"go replaced by a fork":     {sourceNode(ManagerGo, "github.com/up/stream", "v1.0.0", "github.com/acme/fork@v1.1.0"), "https://github.com/acme/fork"},
		"npm object":                {sourceNode(ManagerNPM, "@acme/ui", "1.0.0", "https://registry.npmjs.org/@acme/ui/-/ui-1.0.0.tgz"), "https://github.com/acme/ui"},
		"npm shorthand":             {sourceNode(ManagerPNPM, "plain", "1.0.0", ""), "https://github.com/acme/plain"},
		"npm alias":                 {alias, "https://github.com/acme/ui"},
		"npm other host":            {sourceNode(ManagerNPM, "private", "1.0.0", ""), "https://git.example.com/team/private"},
		"npm git":                   {sourceNode(ManagerNPM, "plain", "1.0.0", "git+ssh://git@github.com/acme/fork.git#abc"), "https://github.com/acme/fork"},
		"gitlab module":             {sourceNode(ManagerGo, "gitlab.com/team/sub/api/client/v2", "v2.0.0", ""), "https://gitlab.com/team/sub/api"},
		"npm with no repository":    {sourceNode(ManagerNPM, "silent", "1.0.0", ""), ""},
		"npm from a URL":            {sourceNode(ManagerPNPM, "https://pkg.example.com/acme/ui/", "abc", ""), ""},
		"npm from another registry": {sourceNode(ManagerNPM, "plain", "1.0.0", "https://npm.example.com/plain/-/plain-1.0.0.tgz"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			warnings := resolveOne(t, cache, test.node)
			if test.node.Repository != test.want {
				t.Fatalf("repository = %q, want %q (warnings %v)", test.node.Repository, test.want, warnings)
			}
			if (len(warnings) == 0) != (test.want != "") {
				t.Fatalf("unexpected warnings for %q: %v", test.want, warnings)
			}
		})
	}
}

func TestSourceOfALocalPackageIsNotLookedUp(t *testing.T) {
	node := sourceNode(ManagerNPM, "plain", "1.0.0", "../plain")
	node.Local = true
	if warnings := resolveOne(t, &memCache{}, node); len(warnings) != 0 || node.Repository != "" {
		t.Fatalf("local package was looked up: %q %v", node.Repository, warnings)
	}
}

// A lockfile lists thousands of packages, and the registry refuses that many lookups.
func TestOnlyDirectNPMPackagesAreLookedUp(t *testing.T) {
	cache := &memCache{blobs: map[string][]byte{
		"https://registry.npmjs.org/plain/latest": []byte(`{"repository":"acme/plain"}`),
	}}
	transitive := sourceNode(ManagerNPM, "deep", "2.0.0", "")
	transitive.Depth = 2
	parent := sourceNode(ManagerNPM, "plain", "1.0.0", "")
	parent.Children = []*Node{transitive}
	resolveOne(t, &failingCache{*cache}, parent)
	if parent.Repository != "https://github.com/acme/plain" || transitive.Repository != "" || transitive.RepositoryError != "" {
		t.Fatalf("direct = %q, transitive = %q", parent.Repository, transitive.Repository)
	}

	member := sourceNode(ManagerNPM, "plain", "1.0.0", "")
	member.Depth = 2
	member.Location = &Location{}
	workspace := sourceNode(ManagerNPM, "web", "0.0.0", "workspace")
	workspace.Children = []*Node{member}
	resolveOne(t, cache, workspace)
	if member.Repository != "https://github.com/acme/plain" {
		t.Fatalf("a workspace's own dependency was not looked up: %q", member.Repository)
	}
}

// A flat list keeps one node per version, and it can be the transitive one.
func TestATransitivePackageSharesTheSourceOfItsDeclaredTwin(t *testing.T) {
	cache := &memCache{blobs: map[string][]byte{
		"https://registry.npmjs.org/plain/latest":  []byte(`{"repository":"acme/plain"}`),
		"https://registry.npmjs.org/silent/latest": []byte(`{}`),
	}}
	transitive := sourceNode(ManagerNPM, "plain", "1.0.0", "")
	transitive.Depth = 2
	parent := sourceNode(ManagerNPM, "silent", "1.0.0", "")
	parent.Depth, parent.Children = 1, []*Node{transitive}
	declared := sourceNode(ManagerNPM, "plain", "1.0.0", "")
	declared.Depth = 1
	declared.Location = &Location{}
	root := NewNode(ManagerNPM, "root", "")
	root.Children = []*Node{parent, declared}
	resolveSources(context.Background(), []*Node{root}, remoteDepsFromCache(cache))
	nodes, _, _ := flatten([]*Node{root}, nil)
	for _, node := range nodes {
		if node.Name == "plain" && node.Repository != "https://github.com/acme/plain" {
			t.Fatalf("the source is lost from the flat list: %#v", node)
		}
	}
}

func TestSourceOfImages(t *testing.T) {
	labelled := func(source string) ImageConfig { return ImageConfig{Labels: map[string]string{labelSource: source}} }
	cache := &memCache{
		images: map[string]ImageConfig{
			"ghcr.io/acme/api:1":    labelled("https://github.com/acme/api"),
			"docker.io/acme/web:1":  labelled("https://github.com/upstream/web"),
			"docker.io/acme/cli:1":  labelled("https://github.com/acme/monorepo"),
			"docker.io/acme/none:1": {},
			"postgres:17":           {},
		},
		gitDirs: map[string]string{
			"https://github.com/acme/web":  checkoutWith(t, "build/Dockerfile", "FROM scratch\n"),
			"https://github.com/acme/none": checkoutWith(t, "README.md", "not an image\n"),
		},
	}
	for ref, want := range map[string]string{
		"ghcr.io/acme/api:1": "https://github.com/acme/api",
		// The label is the base image's, inherited. The repository of the image's own name builds it.
		"docker.io/acme/web:1": "https://github.com/acme/web",
		// No repository has the image's name, so its label is the only answer there is.
		"docker.io/acme/cli:1": "https://github.com/acme/monorepo",
		// A repository of that name with no Dockerfile proves nothing.
		"docker.io/acme/none:1": "",
		"postgres:17":           "",
	} {
		name, version := splitImageRef(ref)
		node := sourceNode(ManagerImage, name, version, ref)
		warnings := resolveOne(t, cache, node)
		if node.Repository != want {
			t.Errorf("%s: repository = %q, want %q (warnings %v)", ref, node.Repository, want, warnings)
		}
		if node.RepositoryError != "" {
			t.Errorf("%s: an unknown source is not a failure: %s", ref, node.RepositoryError)
		}
	}
}

func TestSourceLookupFailureIsNotAnUnknownSource(t *testing.T) {
	node := sourceNode(ManagerImage, "docker.io/acme/api", "1", "docker.io/acme/api:1")
	warnings := resolveOne(t, &failingCache{}, node)
	if node.Repository != "" || !strings.Contains(node.RepositoryError, "429") {
		t.Fatalf("repository = %q, error = %q", node.Repository, node.RepositoryError)
	}
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v", warnings)
	}
	nodes, _, _ := flatten([]*Node{node}, nil)
	if nodes[0].RepositoryError != node.RepositoryError {
		t.Fatalf("the failure is lost from the flat list: %#v", nodes[0])
	}
}

func TestSourceOfCharts(t *testing.T) {
	const pages = "https://acme.github.io/charts"
	index := `entries:
  stated:
    - {version: 1.0.0, urls: [stated-1.0.0.tgz], sources: ["https://example.com/docs", "https://github.com/acme/stated/tree/main/chart"]}
  homed:
    - {version: 1.0.0, urls: [homed-1.0.0.tgz], home: "https://github.com/acme/homed"}
  app:
    - {version: 1.2.0, urls: [app-1.2.0.tgz]}
  mystery:
    - {version: 1.0.0, urls: [mystery-1.0.0.tgz]}
`
	cache := &memCache{
		blobs: map[string][]byte{pages + "/index.yaml": []byte(index)},
		gitDirs: map[string]string{
			"https://github.com/acme/unlisted": checkoutWith(t, "chart/Chart.yaml", "name: unlisted\nversion: 0.0.0\n"),
			"https://github.com/acme/app":      checkoutWith(t, "chart/Chart.yaml", "name: app\nversion: 0.0.0\n"),
			"https://github.com/acme/mystery":  checkoutWith(t, "chart/Chart.yaml", "name: something-else\nversion: 0.0.0\n"),
		},
	}
	pruned := sourceNode(ManagerHelm, "stated", "0.0.1", pages)
	if warnings := resolveOne(t, cache, pruned); pruned.Repository != "https://github.com/acme/stated" {
		t.Errorf("pruned version: repository = %q (warnings %v)", pruned.Repository, warnings)
	}
	for name, want := range map[string]string{
		"stated": "https://github.com/acme/stated",
		"homed":  "https://github.com/acme/homed",
		"app":    "https://github.com/acme/app",
		// A repository of the chart's name that holds a different chart is not its source.
		"mystery": "",
		// The index keeps recent versions only, and a pinned one can be gone from it.
		"unlisted": "https://github.com/acme/unlisted",
	} {
		node := sourceNode(ManagerHelm, name, ">= 1.0.0", pages)
		warnings := resolveOne(t, cache, node)
		if node.Repository != want {
			t.Errorf("%s: repository = %q, want %q (warnings %v)", name, node.Repository, want, warnings)
		}
	}
}

func TestOneChartNameInTwoRepositoriesHasTwoSources(t *testing.T) {
	index := func(home string) []byte {
		return []byte("entries:\n  app:\n    - {version: 1.0.0, urls: [app.tgz], home: \"https://github.com/" + home + "\"}\n")
	}
	cache := &memCache{blobs: map[string][]byte{
		"https://one.example.com/index.yaml": index("one/app"), "https://two.example.com/index.yaml": index("two/app"),
	}}
	one, two := sourceNode(ManagerHelm, "app", "1.0.0", "https://one.example.com"), sourceNode(ManagerHelm, "app", "1.0.0", "https://two.example.com")
	one.Depth, two.Depth = 1, 1
	if remoteKey(one) == remoteKey(two) {
		t.Fatal("recursive lookup would skip the second repository")
	}
	root := NewNode(ManagerHelm, "root", "")
	root.Children = []*Node{one, two}
	resolveSources(context.Background(), []*Node{root}, remoteDepsFromCache(cache))
	if one.Repository != "https://github.com/one/app" || two.Repository != "https://github.com/two/app" {
		t.Fatalf("repositories = %q and %q", one.Repository, two.Repository)
	}
	nodes, edges, _ := flatten([]*Node{root}, nil)
	if len(nodes) != 3 || len(edges) != 2 {
		t.Fatalf("expected root and two distinct chart dependencies, got %v and %v", nodes, edges)
	}
	for i, chart := range []*Node{one, two} {
		node, edge := nodes[i+1], edges[i]
		if node.Source != chart.Source || node.Repository != chart.Repository || edge.From != root.ID || edge.To != node.ID {
			t.Fatalf("incorrect flat dependency for %s: %+v via %+v", chart.Source, node, edge)
		}
	}
}

func TestAChartThatIsNotInARepositoryIsNotFetched(t *testing.T) {
	for source, looked := range map[string]bool{"file://../common": false, "flux-system/bitnami": true, "oci://ghcr.io/acme/charts": true} {
		node := sourceNode(ManagerHelm, "common", "1.0.0", source)
		warnings := resolveOne(t, &failingCache{}, node)
		if node.Repository != "" || node.RepositoryError != "" || (len(warnings) > 0) != looked {
			t.Errorf("%s: repository = %q, error = %q, warnings = %v", source, node.Repository, node.RepositoryError, warnings)
		}
	}
}

func TestNothingToScanIsNotAFailedScan(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "--quiet").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	writeFile(t, filepath.Join(dir, "deploy.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n")
	for _, managers := range [][]Manager{{ManagerGo}, {ManagerImage, ManagerHelm}} {
		if _, err := Scan(context.Background(), dir, Options{Managers: managers, MaxDepth: 1}); !errors.Is(err, ErrNoDependencies) {
			t.Errorf("%v: error = %v", managers, err)
		}
	}
	writeFile(t, filepath.Join(dir, "go.mod"), "module x\n\nrequire (\n")
	_, err := Scan(context.Background(), dir, Options{Managers: []Manager{ManagerGo}, MaxDepth: 1})
	if err == nil || errors.Is(err, ErrNoDependencies) {
		t.Errorf("a go.mod that cannot be read: error = %v", err)
	}
}

// A Mission Control View declares the type of its column named image the way a pod
// names the image it runs.
func TestTemplateColumnTypeIsNotAnImage(t *testing.T) {
	got := imageValuesInTemplate("columns:\n  image: string\ncontainers:\n  - image: busybox\n")
	if len(got) != 1 || got[0] != "busybox" {
		t.Fatalf("images = %v", got)
	}
}
