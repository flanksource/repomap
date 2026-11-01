package deps

import (
	"context"
	"github.com/flanksource/repomap/deps/security"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("security review regressions", func() {
	It("retains each image occurrence when reports are grouped repeatedly", func() {
		change := &security.ImageChange{Before: security.ImageReport{Reference: "example/base:1.0", DigestReference: "example/base@sha256:" + strings.Repeat("a", 64)}}
		plans := []UpdatePlan{{Manager: ManagerImage, Name: "example/base", File: "Dockerfile", Scope: "line/1", ImageSecurity: change}, {Manager: ManagerImage, Name: "example/base", File: "Dockerfile.dev", Scope: "line/2", ImageSecurity: change}}
		grouped := coalesceSecurityImages(plans)
		Expect(grouped).To(HaveLen(1))
		Expect(grouped[0].Consumers).To(Equal([]string{"Dockerfile (line/1)", "Dockerfile.dev (line/2)"}))
		Expect(coalesceSecurityImages(grouped)).To(Equal(grouped))
	})
	It("validates explicitly selected safe Go pseudo-versions with the Go resolver", func() {
		version := "v1.2.1-0.20261003002531-6258dcebc4e2"
		candidate := UpdateCandidate{Manager: ManagerGo, Name: "example.com/lib", Current: "v1.0.0"}
		candidate.Security = append(candidate.Security, securityAlert("go.mod", "go", candidate.Name))
		runner := &updateFakeRunner{responses: map[string]CommandResult{"go list -m -json example.com/lib@" + version: {Stdout: `{"Path":"example.com/lib","Version":"` + version + `"}`}}}
		opts := UpdateOptions{Runner: runner, Version: version}
		_, skip := explicitVersionSkip(context.Background(), candidate, opts)
		Expect(skip).To(BeFalse())
		runner.responses["go list -m -json example.com/lib@"+version] = CommandResult{Stdout: `{"Path":"example.com/other","Version":"` + version + `"}`}
		plan, skip := explicitVersionSkip(context.Background(), candidate, opts)
		Expect(skip).To(BeTrue())
		Expect(plan.Error).To(ContainSubstring("instead of"))
	})
	It("ignores absent optional peers while retaining vulnerable installed dependencies", func() {
		root := GinkgoT().TempDir()
		file := filepath.Join(root, "package-lock.json")
		writeNodeFixture(root, "package-lock.json", `{"name":"example-app","packages":{"":{"dependencies":{"parent":"1.0.0"}},"node_modules/parent":{"version":"1.0.0","peerDependencies":{"optional-editor":"*"},"peerDependenciesMeta":{"optional-editor":{"optional":true}},"dependencies":{"nested-lib":"1.0.0"}},"node_modules/nested-lib":{"version":"1.0.0"}}}`)
		chains, err := nodeImportChains(nodeChainOptions{File: file, Name: "nested-lib"})
		Expect(err).NotTo(HaveOccurred())
		Expect(chains).To(Equal([][]string{{"example-app", "parent@1.0.0", "nested-lib@1.0.0"}}))
	})
	It("extracts a tag before its digest including a registry port", func() {
		Expect(imageVersionOnly("registry.example:5000/go:1.27.3-bookworm@sha256:" + strings.Repeat("a", 64))).To(Equal("1.27.3-bookworm"))
	})
	It("reports a missing security lockfile instead of parsing a manifest range", func() {
		_, err := nodeSecurityVersion(UpdateCandidate{Manager: ManagerNPM, Dir: GinkgoT().TempDir(), Name: "example-lib", Current: "^1.0.0"})
		Expect(err).To(MatchError(ContainSubstring("missing lockfile")))
	})
	It("coalesces repeated advisory findings without duplicating chains", func() {
		plan := UpdatePlan{Manager: ManagerNPM, Name: "nested-lib", File: "package-lock.json", Skipped: "manual remediation required: update the parent dependency", ImportChains: [][]string{{"app", "parent", "nested-lib"}}}
		plan.Security = append(plan.Security, securityAlert(plan.File, "npm", plan.Name))
		plans, err := finishUpdate([]UpdatePlan{plan, plan})
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].Security).To(HaveLen(1))
		Expect(plans[0].ImportChains).To(HaveLen(1))
	})
	It("preserves failures for missing required lock entries", func() {
		root := GinkgoT().TempDir()
		writeNodeFixture(root, "package-lock.json", `{"packages":{"":{"dependencies":{"required-lib":"1.0.0"}}}}`)
		_, err := nodeImportChains(nodeChainOptions{File: filepath.Join(root, "package-lock.json"), Name: "required-lib"})
		Expect(err).To(HaveOccurred())
	})
})
