package deps

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/flanksource/repomap/deps/security"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func writeNodeFixture(root, relative, content string) {
	file := filepath.Join(root, relative)
	Expect(os.MkdirAll(filepath.Dir(file), 0o755)).To(Succeed())
	Expect(os.WriteFile(file, []byte(content), 0o600)).To(Succeed())
}

func readNodeFixture(root, relative string) string {
	data, err := os.ReadFile(filepath.Join(root, relative))
	Expect(err).NotTo(HaveOccurred())
	return string(data)
}

var _ = Describe("Node security dependency resolution", func() {
	It("filters aliased graph nodes by their registry package identity", func() {
		node := &Node{Name: "short-name", PackageName: "@example/real-lib", Version: "1.0.0", Manager: ManagerNPM, Depth: 1}
		Expect(filterAndPrune(node, []string{"@example/real-lib"}, 0)).NotTo(BeNil())
	})
	It("reports a vulnerable nested copy even when the direct version is safe", func() {
		root := GinkgoT().TempDir()
		writeNodeFixture(root, "package.json", `{"name":"example-app","dependencies":{"nested-lib":"2.0.0","parent-lib":"1.0.0"}}`)
		writeNodeFixture(root, "package-lock.json", `{"name":"example-app","packages":{"":{"dependencies":{"nested-lib":"2.0.0","parent-lib":"1.0.0"}},"node_modules/nested-lib":{"version":"2.0.0"},"node_modules/parent-lib":{"version":"1.0.0","dependencies":{"nested-lib":"1.0.0"}},"node_modules/parent-lib/node_modules/nested-lib":{"version":"1.0.0"}}}`)
		runner := &updateFakeRunner{}
		plans, err := Update(context.Background(), root, UpdateOptions{Security: true, Check: true, Managers: []Manager{ManagerNPM}, Repository: "acme/app", Runner: securityRunner{root: root, fake: runner}, AlertSource: alertSourceFunc(func(context.Context, string) ([]security.Alert, error) {
			return []security.Alert{securityAlert("package-lock.json", "npm", "nested-lib")}, nil
		})})
		Expect(err).NotTo(HaveOccurred())
		var transitive []UpdatePlan
		for _, plan := range plans {
			if strings.Contains(plan.Skipped, "manual remediation") {
				transitive = append(transitive, plan)
			}
		}
		Expect(transitive).To(HaveLen(1))
		Expect(transitive[0].ImportChains).To(Equal([][]string{{"example-app", "parent-lib@1.0.0", "nested-lib@1.0.0"}}))
		Expect(runner.ran()).To(BeEmpty())
	})
	It("resolves workspace dependencies from the nearest lock entry in the shared npm lockfile", func() {
		root := GinkgoT().TempDir()
		dir := filepath.Join(root, "packages", "web")
		writeNodeFixture(root, "package.json", `{"name":"example-workspace","workspaces":["packages/*"]}`)
		writeNodeFixture(root, "packages/web/package.json", `{"name":"example-web","dependencies":{"example-lib":"^1.0.0"}}`)
		writeNodeFixture(root, "package-lock.json", `{"lockfileVersion":3,"packages":{"":{"workspaces":["packages/*"]},"packages/web":{"dependencies":{"example-lib":"^1.0.0"}},"node_modules/example-lib":{"version":"1.0.0"},"packages/web/node_modules/example-lib":{"version":"1.1.0"}}}`)
		candidates, err := DiscoverUpdateCandidates(dir, []Manager{ManagerNPM}, DiscoverFilter{})
		Expect(err).NotTo(HaveOccurred())
		Expect(candidates).To(HaveLen(1))
		version, err := nodeSecurityVersion(candidates[0])
		Expect(err).NotTo(HaveOccurred())
		Expect(version).To(Equal("1.1.0"))
		command, err := updateCommand(candidates[0], "2.0.0")
		Expect(err).NotTo(HaveOccurred())
		Expect(command.Dir).To(Equal(root))
		Expect(command.Args).To(ContainElements("--workspace", "packages/web"))
		Expect(workspaceFiles(candidates[0])).To(ContainElement(filepath.Join(root, "package-lock.json")))
	})
	It("keeps transitive chains within the selected npm workspace", func() {
		root := GinkgoT().TempDir()
		web := filepath.Join(root, "packages", "web")
		writeNodeFixture(root, "package.json", `{"name":"example-workspace","workspaces":["packages/*"]}`)
		writeNodeFixture(root, "packages/web/package.json", `{"name":"example-web","dependencies":{"parent-lib":"1.0.0"}}`)
		writeNodeFixture(root, "packages/other/package.json", `{"name":"example-other","dependencies":{"parent-lib":"1.0.0"}}`)
		writeNodeFixture(root, "package-lock.json", `{"name":"example-workspace","packages":{"":{},"packages/web":{"name":"example-web","dependencies":{"parent-lib":"1.0.0"}},"packages/other":{"name":"example-other","dependencies":{"parent-lib":"1.0.0"}},"node_modules/parent-lib":{"version":"1.0.0","dependencies":{"nested-lib":"1.0.0"}},"node_modules/nested-lib":{"version":"1.0.0"}}}`)
		plans, err := Update(context.Background(), web, UpdateOptions{Security: true, Check: true, Filters: []string{"nested-lib"}, Managers: []Manager{ManagerNPM}, Repository: "acme/app", Runner: securityRunner{root: root, fake: &updateFakeRunner{}}, AlertSource: alertSourceFunc(func(context.Context, string) ([]security.Alert, error) {
			return []security.Alert{securityAlert("package-lock.json", "npm", "nested-lib")}, nil
		})})
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].ImportChains).To(Equal([][]string{{"example-workspace", "example-web", "parent-lib@1.0.0", "nested-lib@1.0.0"}}))
	})
	It("does not send locally linked npm workspace dependencies to the registry", func() {
		root := GinkgoT().TempDir()
		writeNodeFixture(root, "package.json", `{"name":"example-workspace","workspaces":{"packages":["packages/*"]}}`)
		writeNodeFixture(root, "packages/web/package.json", `{"name":"example-web","dependencies":{"local-lib":"^1.0.0","remote-lib":"1.0.0"}}`)
		writeNodeFixture(root, "packages/local/package.json", `{"name":"local-lib","version":"1.1.0"}`)
		candidates, err := DiscoverUpdateCandidates(root, []Manager{ManagerNPM}, DiscoverFilter{})
		Expect(err).NotTo(HaveOccurred())
		Expect(candidates).To(HaveLen(1))
		Expect(candidates[0].Name).To(Equal("remote-lib"))
	})
	It("serializes npm workspace updates that share a root lockfile", func() {
		root := GinkgoT().TempDir()
		writeNodeFixture(root, "package.json", `{"name":"example-workspace","workspaces":["packages/*"]}`)
		for _, member := range []string{"web", "worker"} {
			writeNodeFixture(root, "packages/"+member+"/package.json", `{"name":"example-`+member+`","dependencies":{"remote-lib":"1.0.0"}}`)
		}
		candidates, err := DiscoverUpdateCandidates(root, []Manager{ManagerNPM}, DiscoverFilter{})
		Expect(err).NotTo(HaveOccurred())
		Expect(candidates).To(HaveLen(2))
		requests := []updateRequest{{Candidate: candidates[0], Version: "2.0.0"}, {Candidate: candidates[1], Version: "2.0.0"}}
		lanes := groupUpdateBatchesIntoLanes(groupUpdateRequestsIntoBatches(requests))
		Expect(lanes).To(HaveLen(1))
		Expect(lanes[0].Batches).To(HaveLen(2))
	})
	It("keeps registry package identity separate from an npm dependency alias", func() {
		root := GinkgoT().TempDir()
		writeNodeFixture(root, "package.json", `{"name":"example-app","dependencies":{"short-name":"npm:@example/real-lib@^1.0.0"}}`)
		candidates, err := DiscoverUpdateCandidates(root, []Manager{ManagerNPM}, DiscoverFilter{})
		Expect(err).NotTo(HaveOccurred())
		Expect(candidates).To(HaveLen(1))
		Expect(candidates[0].PackageName).To(Equal("@example/real-lib"))
		Expect(candidates[0].Current).To(Equal("^1.0.0"))
		command, err := updateCommand(candidates[0], "2.0.0")
		Expect(err).NotTo(HaveOccurred())
		Expect(command.Args).To(ContainElement("short-name@npm:@example/real-lib@2.0.0"))
	})
	It("uses intermediate hoisted npm dependencies before the root copy", func() {
		packages := map[string]packageLockItem{"node_modules/a/node_modules/example-lib": {Version: "1.0.0"}, "node_modules/example-lib": {Version: "2.0.0"}}
		_, item, found := findPackageLockChild("node_modules/a/node_modules/b", "example-lib", packages)
		Expect(found).To(BeTrue())
		Expect(item.Version).To(Equal("1.0.0"))
	})
	It("keeps pnpm peer snapshots separate when building security import chains", func() {
		root := GinkgoT().TempDir()
		file := filepath.Join(root, "pnpm-lock.yaml")
		writeNodeFixture(root, "pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      parent-lib:\n        version: 1.0.0(peer-lib@1.0.0)\npackages:\n  parent-lib@1.0.0: {}\n  nested-lib@1.0.0: {}\n  nested-lib@2.0.0: {}\nsnapshots:\n  parent-lib@1.0.0(peer-lib@1.0.0):\n    dependencies:\n      nested-lib: 1.0.0\n  parent-lib@1.0.0(peer-lib@2.0.0):\n    dependencies:\n      nested-lib: 2.0.0\n  nested-lib@1.0.0: {}\n  nested-lib@2.0.0: {}\n")
		chains, err := nodeImportChains(nodeChainOptions{File: file, Name: "nested-lib"})
		Expect(err).NotTo(HaveOccurred())
		Expect(chains).To(Equal([][]string{{filepath.Base(root), ".", "parent-lib@1.0.0", "nested-lib@1.0.0"}}))
	})
	It("uses resolved pnpm peer dependencies instead of peer compatibility ranges", func() {
		root := GinkgoT().TempDir()
		file := filepath.Join(root, "pnpm-lock.yaml")
		writeNodeFixture(root, "pnpm-lock.yaml", "lockfileVersion: '6.0'\nimporters:\n  .:\n    dependencies:\n      parent-lib:\n        version: 1.0.0(nested-lib@1.0.0)\npackages:\n  /parent-lib@1.0.0(nested-lib@1.0.0):\n    peerDependencies:\n      nested-lib: ^1.0.0\n      optional-peer: '*'\n    dependencies:\n      nested-lib: 1.0.0\n  /nested-lib@1.0.0: {}\n")
		chains, err := nodeImportChains(nodeChainOptions{File: file, Name: "nested-lib"})
		Expect(err).NotTo(HaveOccurred())
		Expect(chains).To(Equal([][]string{{filepath.Base(root), ".", "parent-lib@1.0.0", "nested-lib@1.0.0"}}))
	})
})
