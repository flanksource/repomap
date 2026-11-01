package deps

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/flanksource/clicky"
	"github.com/flanksource/repomap/imageupdate"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("security workspace and import chains", func() {
	It("keeps import chains structured in successful and failed JSON results", func() {
		plans := []UpdatePlan{{Manager: ManagerNPM, Name: "nested-lib", ImportChains: [][]string{{"app", "parent-lib", "nested-lib"}}}}
		output, err := clicky.Format(UpdatePlans(plans), clicky.FormatOptions{Format: "json"})
		Expect(err).NotTo(HaveOccurred())
		var success []struct {
			ImportChains [][]string `json:"import_chains"`
		}
		Expect(json.Unmarshal([]byte(output), &success)).To(Succeed())
		Expect(success[0].ImportChains).To(Equal(plans[0].ImportChains))
		plans[0].Error = "example failure"
		_, updateErr := finishUpdate(plans)
		output, err = clicky.Format(updateErr, clicky.FormatOptions{Format: "json"})
		Expect(err).NotTo(HaveOccurred())
		var failure []struct {
			ImportChains [][]string `json:"import_chains"`
			Status       string     `json:"status"`
		}
		Expect(json.Unmarshal([]byte(output), &failure)).To(Succeed())
		Expect(failure[0].ImportChains).To(Equal(plans[0].ImportChains))
		Expect(failure[0].Status).To(Equal("failed [1]"))
	})
	It("follows external go.work use entries only with recursive discovery", func() {
		root := GinkgoT().TempDir()
		app, sibling := filepath.Join(root, "app"), filepath.Join(root, "sibling")
		for _, dir := range []string{app, sibling} {
			Expect(os.MkdirAll(dir, 0o755)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/"+filepath.Base(dir)+"\n\ngo 1.26\nrequire example.com/lib v1.0.0\n"), 0o600)).To(Succeed())
		}
		Expect(os.WriteFile(filepath.Join(app, "go.work"), []byte("go 1.26\nuse (\n .\n ../sibling\n)\n"), 0o600)).To(Succeed())
		plain, err := DiscoverUpdateCandidates(app, []Manager{ManagerGo}, DiscoverFilter{})
		Expect(err).NotTo(HaveOccurred())
		Expect(plain).To(HaveLen(1))
		recursive, err := DiscoverUpdateCandidates(app, []Manager{ManagerGo}, DiscoverFilter{Recursive: true})
		Expect(err).NotTo(HaveOccurred())
		Expect(recursive).To(HaveLen(2))
	})
	It("shows a Node transitive chain from the workspace lockfile", func() {
		dir := GinkgoT().TempDir()
		lock := filepath.Join(dir, "package-lock.json")
		Expect(os.WriteFile(lock, []byte(`{"name":"example-app","packages":{"":{"dependencies":{"parent-lib":"1.0.0"}},"node_modules/parent-lib":{"version":"1.0.0","dependencies":{"nested-lib":"1.0.0"}},"node_modules/nested-lib":{"version":"1.0.0"}}}`), 0o600)).To(Succeed())
		chains, err := nodeImportChains(nodeChainOptions{File: lock, Name: "nested-lib"})
		Expect(err).NotTo(HaveOccurred())
		Expect(chains).To(Equal([][]string{{"example-app", "parent-lib@1.0.0", "nested-lib@1.0.0"}}))
	})
	It("uses actual Go package import chains for an indirect requirement", func() {
		runner := &updateFakeRunner{responses: map[string]CommandResult{"go mod why -m example.com/lib": {Stdout: "# example.com/lib\nexample.com/app\nexample.com/parent/pkg\nexample.com/lib/pkg\n"}}}
		chains, err := goImportChains(context.Background(), UpdateCandidate{Name: "example.com/lib"}, runner)
		Expect(err).NotTo(HaveOccurred())
		Expect(chains).To(Equal([][]string{{"example.com/app", "example.com/parent/pkg", "example.com/lib/pkg"}}))
	})
	It("rejects missing go.work modules instead of omitting them", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "go.work"), []byte("go 1.26\nuse ./missing\n"), 0o600)).To(Succeed())
		_, err := DiscoverUpdateCandidates(dir, []Manager{ManagerGo}, DiscoverFilter{Recursive: true})
		Expect(err).To(HaveOccurred())
	})
	It("matches alert manifests through a symlinked checkout", func() {
		dir := GinkgoT().TempDir()
		physical := filepath.Join(dir, "physical")
		alias := filepath.Join(dir, "alias")
		Expect(os.MkdirAll(physical, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(physical, "package.json"), []byte(`{}`), 0o600)).To(Succeed())
		Expect(os.Symlink(physical, alias)).To(Succeed())
		Expect(candidateAlertManifest(UpdateCandidate{File: filepath.Join(alias, "package.json"), Dir: alias}, filepath.Join(physical, "package.json"))).To(BeTrue())
		Expect(withinPath(alias, filepath.Join(physical, "package.json"))).To(BeTrue())
	})
	It("groups sibling modules by their own Git checkout from an unversioned workspace root", func() {
		dir := GinkgoT().TempDir()
		var candidates []UpdateCandidate
		for _, name := range []string{"app", "sibling"} {
			module := filepath.Join(dir, name)
			Expect(os.MkdirAll(module, 0o755)).To(Succeed())
			file := filepath.Join(module, "go.mod")
			Expect(os.WriteFile(file, []byte("module example.com/"+name+"\ngo 1.26\n"), 0o600)).To(Succeed())
			Expect(prepareUpdateTestRepo(module)).To(Succeed())
			candidates = append(candidates, UpdateCandidate{Manager: ManagerGo, Dir: module, File: file})
		}
		checkouts, err := securityCheckouts(context.Background(), dir, candidates, UpdateOptions{Runner: ExecRunner{}})
		Expect(err).NotTo(HaveOccurred())
		Expect(checkouts).To(HaveLen(2))
		Expect(checkouts[0].candidates).To(HaveLen(1))
		Expect(checkouts[1].candidates).To(HaveLen(1))
	})
	It("discovers and surgically edits a Dockerfile base reference", func() {
		dir := GinkgoT().TempDir()
		file := filepath.Join(dir, "Dockerfile")
		content := "FROM --platform=linux/amd64 example/base:1.0.0 AS build\nFROM build AS final\n"
		Expect(os.WriteFile(file, []byte(content), 0o600)).To(Succeed())
		candidates, err := discoverDockerfileCandidates(dir)
		Expect(err).NotTo(HaveOccurred())
		Expect(candidates).To(HaveLen(1))
		result, err := imageupdate.Edit(content, *candidates[0].Target, "example/base:2.0.0")
		Expect(err).NotTo(HaveOccurred())
		Expect(result.NewContent).To(Equal("FROM --platform=linux/amd64 example/base:2.0.0 AS build\nFROM build AS final\n"))
	})
})
