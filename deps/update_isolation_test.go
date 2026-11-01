package deps

import (
	"context"
	"errors"
	"github.com/flanksource/repomap/deps/security"
	"github.com/flanksource/repomap/imageupdate"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"strings"
)

var _ = Describe("update failure isolation", func() {
	It("continues package security checks when an image scan fails", func() {
		dir := GinkgoT().TempDir()
		writeNodeFixture(dir, "package.json", `{"dependencies":{"example-lib":"1.0.0"}}`)
		writeNodeFixture(dir, "package-lock.json", `{"packages":{"":{"dependencies":{"example-lib":"1.0.0"}},"node_modules/example-lib":{"version":"1.0.0"}}}`)
		writeNodeFixture(dir, "Dockerfile", "FROM example/base:1.0.0\n")
		runner := &updateFakeRunner{responses: map[string]CommandResult{"npm view example-lib versions --json": {Stdout: `["1.0.0","2.0.0"]`}}}
		plans, err := Update(context.Background(), dir, UpdateOptions{Security: true, Check: true, Repository: "acme/app", Runner: securityRunner{root: dir, fake: runner}, AlertSource: alertSourceFunc(func(context.Context, string) ([]security.Alert, error) {
			return []security.Alert{securityAlert("package-lock.json", "npm", "example-lib")}, nil
		}), ImageScanner: fixtureImageScanner{}})
		Expect(err).To(HaveOccurred())
		Expect(plans).To(ContainElement(And(HaveField("Manager", ManagerNPM), HaveField("Checked", true))))
	})
	It("stages an independent image after a package command fails", func() {
		dir := GinkgoT().TempDir()
		writeNodeFixture(dir, "Dockerfile", "FROM example/base:1.0.0\n")
		writeNodeFixture(dir, "package.json", `{"dependencies":{"example-lib":"1.0.0"}}`)
		Expect(prepareUpdateTestRepo(dir)).To(Succeed())
		runner := &updateFakeRunner{errors: map[string]error{"npm install --package-lock-only --ignore-scripts --save-prod example-lib@2.0.0": errors.New("registry unavailable")}}
		plans, err := Update(context.Background(), dir, UpdateOptions{Managers: []Manager{ManagerNPM, ManagerImage}, Version: "2.0.0", Runner: runner, ImageResolver: fakeImageVersionResolver{"example/base": {"2.0.0"}}})
		Expect(err).To(HaveOccurred())
		Expect(plans).To(ContainElement(And(HaveField("Manager", ManagerImage), HaveField("Written", true), HaveField("Staged", Not(BeEmpty())))))
		Expect(runner.ran()).To(HaveLen(1))
	})
	It("continues image security checks when GitHub alerts fail", func() {
		dir := GinkgoT().TempDir()
		writeNodeFixture(dir, "package.json", `{"dependencies":{"example-lib":"1.0.0"}}`)
		writeNodeFixture(dir, "Dockerfile", "FROM example/base:1.0.0\n")
		plans, err := Update(context.Background(), dir, UpdateOptions{Security: true, Check: true, Repository: "acme/app", Runner: securityRunner{root: dir, fake: &updateFakeRunner{}}, AlertSource: alertSourceFunc(func(context.Context, string) ([]security.Alert, error) { return nil, errors.New("alerts unavailable") }), ImageScanner: fixtureImageScanner{"example/base:1.0.0": {}}})
		Expect(err).To(HaveOccurred())
		Expect(plans).To(HaveLen(2))
		Expect(plans).To(ContainElement(HaveField("Skipped", "no image vulnerabilities found")))
	})
	It("reports an unresolved-only Dockerfile without scanning or requiring GitHub", func() {
		dir := GinkgoT().TempDir()
		writeNodeFixture(dir, "Dockerfile", "ARG EXTENSIONS_IMAGE\nFROM ${EXTENSIONS_IMAGE}\n")
		Expect(prepareUpdateTestRepo(dir)).To(Succeed())
		plans, err := Update(context.Background(), dir, UpdateOptions{Security: true, Check: true, Managers: []Manager{ManagerImage}, ImageScanner: fixtureImageScanner{}})
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].Skipped).To(ContainSubstring("not scanned"))
	})
	It("stages a valid image update despite an unrelated preflight failure", func() {
		dir := GinkgoT().TempDir()
		writeNodeFixture(dir, "Dockerfile", "FROM example/base:1.0.0\n")
		Expect(prepareUpdateTestRepo(dir)).To(Succeed())
		writeNodeFixture(dir, "package.json", `{"dependencies":{"example-lib":"1.0.0"}}`)
		resolver := fakeImageVersionResolver{"example/base": {"1.0.0", "2.0.0"}}
		plans, err := Update(context.Background(), dir, UpdateOptions{Managers: []Manager{ManagerNPM, ManagerImage}, Version: "2.0.0", ImageResolver: resolver})
		Expect(err).To(HaveOccurred())
		var staged bool
		for _, p := range plans {
			if p.Manager == ManagerImage {
				staged = len(p.Staged) > 0
				Expect(p.Written).To(BeTrue())
			}
			if p.Manager == ManagerNPM {
				Expect(p.Error).To(ContainSubstring("untracked"))
			}
		}
		Expect(staged).To(BeTrue())
		Expect(readNodeFixture(dir, "Dockerfile")).To(Equal("FROM example/base:2.0.0\n"))
	})
	It("retains later Dockerfiles after a malformed base expression", func() {
		dir := GinkgoT().TempDir()
		writeNodeFixture(dir, "Dockerfile.bad", "FROM ${REGISTRY}/${BASE}\n")
		writeNodeFixture(dir, "Dockerfile.good", "FROM alpine:3.20\n")
		Expect(prepareUpdateTestRepo(dir)).To(Succeed())
		candidates, err := DiscoverUpdateCandidates(dir, []Manager{ManagerImage}, DiscoverFilter{})
		Expect(err).To(HaveOccurred())
		Expect(candidates).To(HaveLen(2))
		Expect(strings.Join([]string{candidates[0].discoveryError, candidates[1].discoveryError}, "")).NotTo(BeEmpty())
	})
	It("retains unresolved Dockerfile bases alongside resolvable bases", func() {
		targets, err := imageupdate.ExtractDockerfileTargets("Dockerfile", "ARG EXTENSIONS_IMAGE\nFROM ${EXTENSIONS_IMAGE} AS extensions\nFROM alpine:3.20\nFROM extensions\n")
		Expect(err).NotTo(HaveOccurred())
		Expect(targets).To(HaveLen(2))
	})
	It("continues successful lookups after another manifest cannot be parsed", func() {
		dir := GinkgoT().TempDir()
		writeNodeFixture(dir, "bad/package.json", "{")
		writeNodeFixture(dir, "good/package.json", `{"dependencies":{"example-lib":"1.0.0"}}`)
		runner := &updateFakeRunner{responses: map[string]CommandResult{"npm view example-lib versions --json": {Stdout: `["1.0.0","2.0.0"]`}}}
		plans, err := Update(context.Background(), dir, UpdateOptions{Managers: []Manager{ManagerNPM}, Latest: true, DryRun: true, Runner: runner})
		Expect(err).To(HaveOccurred())
		Expect(plans).To(HaveLen(2))
		var preview bool
		for _, plan := range plans {
			preview = preview || plan.DryRun
		}
		Expect(preview).To(BeTrue())
	})
	It("keeps Go and Node writes in the same directory independent", func() {
		dir := GinkgoT().TempDir()
		requests := []updateRequest{{Candidate: UpdateCandidate{Manager: ManagerGo, Dir: dir, Name: "example/module"}}, {Candidate: UpdateCandidate{Manager: ManagerNPM, Dir: dir, Name: "example-lib"}}}
		Expect(groupUpdateBatchesIntoLanes(groupUpdateRequestsIntoBatches(requests))).To(HaveLen(2))
	})
})
