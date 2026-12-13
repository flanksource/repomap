package deps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/flanksource/repomap/deps/security"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const factsDeployment = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: prod
spec:
  template:
    spec:
      containers:
        - name: nginx
          image: nginx:1.25.0
        - name: sidecar
          image: busybox:1.36.1
`

const factsGoMod = "module example.com/app\n\ngo 1.22\n\nrequire example.com/lib v1.2.3\n"

const (
	factsPackageJSON = "{\n  \"name\": \"web\",\n  \"dependencies\": {\n    \"example-lib\": \"^1.0.0\"\n  }\n}\n"
	factsPackageLock = `{"lockfileVersion":3,"packages":{"":{"dependencies":{"example-lib":"^1.0.0"}},"node_modules/example-lib":{"version":"1.0.0"}}}`
)

func gitInDir(dir string, args ...string) {
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), string(out))
}

func sha256Hex(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func newFactsRepo() string {
	dir, err := filepath.EvalSymlinks(GinkgoT().TempDir())
	Expect(err).NotTo(HaveOccurred())
	gitInDir(dir, "init", "--quiet")
	for file, content := range map[string]string{
		"go.mod": factsGoMod, "web/package.json": factsPackageJSON, "web/package-lock.json": factsPackageLock, "deploy/app.yaml": factsDeployment,
	} {
		writeNodeFixture(dir, file, content)
	}
	gitInDir(dir, "add", "--", "go.mod", "web", "deploy")
	gitInDir(dir, "commit", "--quiet", "-m", "fixture")
	return dir
}

var _ = Describe("Facts", func() {
	var dir string
	var opts FactsOptions
	BeforeEach(func() {
		dir = newFactsRepo()
		opts = FactsOptions{Scan: Options{MaxDepth: 1}}
	})

	It("reports declaration locations, manifests, resources and a clean git root", func() {
		facts, err := Facts(context.Background(), dir, opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(facts.Version).To(Equal(FactsVersion))
		Expect(facts.Root.Dir).To(Equal(dir))
		Expect(facts.Root.Commit).To(MatchRegexp(`^[0-9a-f]{40}$`))
		Expect(facts.Root.Dirty).To(BeFalse())

		declared := map[string]*Location{}
		for _, dep := range facts.Dependencies {
			if dep.Direct {
				declared[dep.ID] = dep.Location
			}
		}
		Expect(declared).To(Equal(map[string]*Location{
			"go:example.com/lib@v1.2.3": {File: "go.mod", StartLine: 5, StartColumn: 9, EndLine: 5, EndColumn: 31},
			"npm:example-lib@1.0.0":     {File: "web/package.json", StartLine: 4, StartColumn: 5, EndLine: 4, EndColumn: 28},
			"image:nginx@1.25.0":        {File: "deploy/app.yaml", StartLine: 11, StartColumn: 18, EndLine: 11, EndColumn: 30},
			"image:busybox@1.36.1":      {File: "deploy/app.yaml", StartLine: 13, StartColumn: 18, EndLine: 13, EndColumn: 32},
		}))

		Expect(facts.Manifests).To(ConsistOf(
			FactManifest{Path: "go.mod", SHA256: sha256Hex(factsGoMod)},
			FactManifest{Path: "web/package.json", SHA256: sha256Hex(factsPackageJSON)},
			FactManifest{Path: "deploy/app.yaml", SHA256: sha256Hex(factsDeployment)},
		))

		Expect(facts.Resources).To(HaveLen(1))
		resource := facts.Resources[0]
		Expect(resource.Ref).To(And(HaveField("Kind", "Deployment"), HaveField("Name", "web"), HaveField("Namespace", "prod")))
		Expect(resource.Location).To(Equal(Location{File: "deploy/app.yaml", StartLine: 1, StartColumn: 1, EndLine: 13, EndColumn: 32}))
		Expect(resource.Containers).To(Equal([]FactContainer{
			{Name: "nginx", Location: Location{File: "deploy/app.yaml", StartLine: 11, StartColumn: 18, EndLine: 11, EndColumn: 30}, Images: []string{"image:nginx@1.25.0"}},
			{Name: "sidecar", Location: Location{File: "deploy/app.yaml", StartLine: 13, StartColumn: 18, EndLine: 13, EndColumn: 32}, Images: []string{"image:busybox@1.36.1"}},
		}))
	})

	It("flags a dirty tree with the newest dirty file mtime in UTC", func() {
		modified := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		file := filepath.Join(dir, "go.mod")
		Expect(os.WriteFile(file, []byte(factsGoMod+"\n"), 0o600)).To(Succeed())
		Expect(os.Chtimes(file, modified, modified)).To(Succeed())
		facts, err := Facts(context.Background(), dir, opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(facts.Root.Dirty).To(BeTrue())
		Expect(facts.Root.DirtyTime).To(Equal("2026-01-02T03:04:05Z"))
	})

	It("scopes locations to the repository root when scanning a subdirectory", func() {
		facts, err := Facts(context.Background(), filepath.Join(dir, "web"), opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(facts.Dependencies).To(ContainElement(HaveField("Location", HaveField("File", "web/package.json"))))
		Expect(facts.Dependencies).To(ContainElement(HaveField("Project", "web")))
	})

	It("fails when a direct dependency has no declaration location", func() {
		writeNodeFixture(dir, "web/package.json", "{\"name\":\"web\"}\n")
		_, err := Facts(context.Background(), dir, FactsOptions{Scan: Options{MaxDepth: 1, Managers: []Manager{ManagerNPM}}})
		Expect(err).To(MatchError(MatchRegexp(`example-lib.*no declaration location`)))
	})

	It("projects security plans onto scanned dependencies with the declaration location", func() {
		alert := securityAlert("web/package-lock.json", "npm", "example-lib")
		alert.Advisory.CVE, alert.Advisory.Summary = "CVE-2026-0001", "prototype pollution"
		runner := &updateFakeRunner{responses: map[string]CommandResult{"npm view example-lib versions --json": {Stdout: `["1.0.0","1.2.0","2.0.0"]`}}}
		opts.Security = true
		opts.Update = UpdateOptions{Repository: "acme/app", Managers: []Manager{ManagerNPM}, Runner: securityRunner{root: dir, fake: runner}, AlertSource: alertSourceFunc(func(context.Context, string) ([]security.Alert, error) {
			return []security.Alert{alert}, nil
		})}
		facts, err := Facts(context.Background(), dir, opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(facts.SecurityUpdates).To(Equal([]FactSecurity{{
			DependencyID: "npm:example-lib@1.0.0", GHSA: "GHSA-example", CVE: "CVE-2026-0001", Severity: "high",
			Summary: "prototype pollution", URL: "https://example.com/alert/1", VulnerableRange: "< 1.2.0",
			CurrentVersion: "1.0.0", TargetVersion: "2.0.0",
			Location: Location{File: "web/package.json", StartLine: 4, StartColumn: 5, EndLine: 4, EndColumn: 28},
		}}))
		Expect(facts.Manifests).To(ContainElement(HaveField("Path", "web/package.json")))
	})
})
