package deps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/flanksource/repomap/deps/security"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type alertSourceFunc func(context.Context, string) ([]security.Alert, error)

func (f alertSourceFunc) Alerts(ctx context.Context, repo string) ([]security.Alert, error) {
	return f(ctx, repo)
}

type securityRunner struct {
	root string
	fake *updateFakeRunner
}

func (r securityRunner) Run(ctx context.Context, command Command) (CommandResult, error) {
	if command.Name == "git" && len(command.Args) > 0 && command.Args[0] == "rev-parse" {
		return CommandResult{Stdout: r.root}, nil
	}
	return r.fake.Run(ctx, command)
}

func securityAlert(manifest, ecosystem, name string) security.Alert {
	var alert security.Alert
	Expect(json.Unmarshal([]byte(`{"number":1,"state":"open","html_url":"https://example.com/alert/1","dependency":{"package":{"ecosystem":"npm","name":"example-lib"}},"security_advisory":{"severity":"high","ghsa_id":"GHSA-example"},"security_vulnerability":{"package":{"ecosystem":"npm","name":"example-lib"},"vulnerable_version_range":"< 1.2.0"}}`), &alert)).To(Succeed())
	alert.Dependency.Manifest = manifest
	alert.Dependency.Package = security.Package{Ecosystem: ecosystem, Name: name}
	alert.Vulnerability.Package = alert.Dependency.Package
	return alert
}

var _ = Describe("security dependency updates", func() {
	var dir string
	var options UpdateOptions
	var runner *updateFakeRunner
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"example-app","dependencies":{"example-lib":"^1.0.0"}}`), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "package-lock.json"), []byte(`{"lockfileVersion":3,"packages":{"":{"dependencies":{"example-lib":"^1.0.0"}},"node_modules/example-lib":{"version":"1.0.0"}}}`), 0o600)).To(Succeed())
		runner = &updateFakeRunner{responses: map[string]CommandResult{"npm view example-lib versions --json": {Stdout: `["1.0.0","1.2.0","2.0.0"]`}}}
		options = UpdateOptions{Security: true, Repository: "acme/app", Check: true, Runner: securityRunner{root: dir, fake: runner}, AlertSource: alertSourceFunc(func(context.Context, string) ([]security.Alert, error) {
			return []security.Alert{securityAlert("package-lock.json", "npm", "example-lib")}, nil
		})}
	})
	It("checks the latest safe stable version without writing", func() {
		before, err := os.ReadFile(filepath.Join(dir, "package-lock.json"))
		Expect(err).NotTo(HaveOccurred())
		plans, err := Update(context.Background(), dir, options)
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].NewVersion).To(Equal("2.0.0"))
		Expect(plans[0].Security).To(HaveLen(1))
		after, err := os.ReadFile(filepath.Join(dir, "package-lock.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(after).To(Equal(before))
	})
	It("applies filters against the declared version before resolving the exact version", func() {
		options.Filters = []string{"^1.0.0"}
		plans, err := Update(context.Background(), dir, options)
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].NewVersion).To(Equal("2.0.0"))
	})
	It("reports stale alerts without registry lookups", func() {
		Expect(os.WriteFile(filepath.Join(dir, "package-lock.json"), []byte(`{"packages":{"node_modules/example-lib":{"version":"1.2.0"}}}`), 0o600)).To(Succeed())
		plans, err := Update(context.Background(), dir, options)
		Expect(err).NotTo(HaveOccurred())
		Expect(plans[0].Skipped).To(Equal("already fixed locally"))
		Expect(runner.ran()).To(BeEmpty())
	})
	It("identifies stale alerts for packages absent from the local graph", func() {
		options.AlertSource = alertSourceFunc(func(context.Context, string) ([]security.Alert, error) {
			return []security.Alert{securityAlert("package-lock.json", "npm", "nested-lib")}, nil
		})
		plans, err := Update(context.Background(), dir, options)
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].Skipped).To(Equal("not affected in the local dependency graph"))
		Expect(runner.ran()).To(BeEmpty())
	})
	It("rejects an unsafe explicit version before running a mutating command", func() {
		options.Check, options.DryRun, options.Version = false, true, "1.0.5"
		_, err := Update(context.Background(), dir, options)
		Expect(err).To(HaveOccurred())
		for _, command := range runner.ran() {
			Expect(strings.HasPrefix(command, "npm install")).To(BeFalse())
		}
	})
	It("does not consider a vulnerable prerelease fixed", func() {
		alert := securityAlert("go.mod", "go", "example.com/lib")
		affected, err := alert.Affected("v1.1.0-20260101000000-abcdefabcdef")
		Expect(err).NotTo(HaveOccurred())
		Expect(affected).To(BeTrue())
	})
	It("includes Go indirect requirements and resolves their latest stable version", func() {
		Expect(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/app\n\ngo 1.26\n\nrequire example.com/lib v1.0.0 // indirect\n"), 0o600)).To(Succeed())
		options.Managers = []Manager{ManagerGo}
		options.AlertSource = alertSourceFunc(func(context.Context, string) ([]security.Alert, error) {
			return []security.Alert{securityAlert("go.mod", "go", "example.com/lib")}, nil
		})
		runner.responses["go list -m -json example.com/lib"] = CommandResult{Stdout: `{"Version":"v1.0.0"}`}
		runner.responses["go mod why -m example.com/lib"] = CommandResult{Stdout: "# example.com/lib\nexample.com/app\nexample.com/lib/pkg\n"}
		runner.responses["go list -m -versions -json example.com/lib"] = CommandResult{Stdout: `{"Versions":["v1.0.0","v1.2.0","v2.0.0"]}`}
		plans, err := Update(context.Background(), dir, options)
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].NewVersion).To(Equal("v2.0.0"))
	})
	It("fails verification when a successful command leaves a vulnerable lockfile", func() {
		candidate := UpdateCandidate{Manager: ManagerNPM, Name: "example-lib", Dir: dir, Scope: "dependencies", Security: []security.Alert{securityAlert("package-lock.json", "npm", "example-lib")}}
		plans := []UpdatePlan{{Written: true}}
		verifySecurityUpdates(context.Background(), []updateRequest{{Candidate: candidate, Version: "2.0.0"}}, plans, options)
		Expect(plans[0].Error).To(ContainSubstring("verify security update"))
	})
	It("applies and stages a verified safe update in a real Git fixture", func() {
		options.Check, options.Latest = false, true
		runner.responses["npm install --package-lock-only --ignore-scripts --save-prod example-lib@2.0.0"] = CommandResult{}
		runner.afterRun = func(command Command) {
			if command.Name == "npm" && command.Args[0] == "install" {
				Expect(os.WriteFile(filepath.Join(dir, "package-lock.json"), []byte(`{"packages":{"node_modules/example-lib":{"version":"2.0.0"}}}`), 0o600)).To(Succeed())
			}
		}
		plans, err := updateInTestRepo(context.Background(), dir, options)
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].Written).To(BeTrue())
		Expect(plans[0].Staged).NotTo(BeEmpty())
	})
	It("reads the exact pnpm importer version with peer suffixes", func() {
		Expect(os.WriteFile(filepath.Join(dir, "pnpm-lock.yaml"), []byte("lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      example-lib:\n        specifier: ^1.0.0\n        version: 1.0.1(peer@2.0.0)\n"), 0o600)).To(Succeed())
		version, err := nodeSecurityVersion(UpdateCandidate{Manager: ManagerPNPM, Dir: dir, Name: "example-lib", Scope: "dependencies"})
		Expect(err).NotTo(HaveOccurred())
		Expect(version).To(Equal("1.0.1"))
	})
	It("matches a shared pnpm lockfile when scanning a catalog consumer subdirectory", func() {
		consumer := filepath.Join(dir, "packages", "web")
		Expect(os.MkdirAll(consumer, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(consumer, "package.json"), []byte(`{"name":"example-web","dependencies":{"example-lib":"catalog:"}}`), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "pnpm-workspace.yaml"), []byte("packages: ['packages/*']\ncatalog:\n  example-lib: ^1.0.0\n"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "pnpm-lock.yaml"), []byte("lockfileVersion: '9.0'\nimporters:\n  packages/web:\n    dependencies:\n      example-lib:\n        specifier: 'catalog:'\n        version: 1.0.0\npackages:\n  example-lib@1.0.0: {}\nsnapshots:\n  example-lib@1.0.0: {}\n"), 0o600)).To(Succeed())
		options.AlertSource = alertSourceFunc(func(context.Context, string) ([]security.Alert, error) {
			return []security.Alert{securityAlert("pnpm-lock.yaml", "npm", "example-lib")}, nil
		})
		runner.responses["pnpm view example-lib versions --json"] = CommandResult{Stdout: `["1.0.0","2.0.0"]`}
		plans, err := Update(context.Background(), consumer, options)
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].NewVersion).To(Equal("2.0.0"))
		Expect(plans[0].SourceFile).To(HaveSuffix("pnpm-workspace.yaml"))
	})
})
