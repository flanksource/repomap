package deps

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/flanksource/repomap/deps/security"
	"github.com/flanksource/repomap/imageupdate"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type fixtureImageScanner map[string]security.ImageReport

func (f fixtureImageScanner) Scan(_ context.Context, reference string) (security.ImageReport, error) {
	report, ok := f[reference]
	if !ok {
		return report, os.ErrNotExist
	}
	report.Reference = reference
	return report, nil
}

var _ = Describe("base image security updates", func() {
	It("preserves tag variants when choosing an automatic upgrade", func() {
		Expect(imageSecurityVersion("1.0.0-alpine", []string{"9.0.0", "2.0.0-alpine", "3.0.0-bookworm", "20260805-alpine"})).To(Equal("2.0.0-alpine"))
		Expect(imageSecurityVersion("3.22.0", []string{"20260805", "3.23.0"})).To(Equal("3.23.0"))
	})
	It("updates a Dockerfile base to the scanned digest without GitHub authentication", func() {
		dir := GinkgoT().TempDir()
		file := filepath.Join(dir, "Dockerfile")
		Expect(os.WriteFile(file, []byte("FROM example/base:1.0.0 AS build\nFROM build\n"), 0o600)).To(Succeed())
		digest := "example/base@sha256:" + strings.Repeat("a", 64)
		scanner := fixtureImageScanner{
			"example/base:1.0.0": {DigestReference: digest, Vulnerabilities: []security.ImageVulnerability{{ID: "CVE-example", Package: "example-lib", Severity: "HIGH"}}},
			"example/base:2.0.0": {DigestReference: digest},
		}
		opts := UpdateOptions{Security: true, Managers: []Manager{ManagerImage}, Latest: true, ImageScanner: scanner, ImageResolver: fakeImageVersionResolver{"example/base": {"1.0.0", "2.0.0"}}}
		plans, err := updateInTestRepo(context.Background(), dir, opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].Written).To(BeTrue())
		Expect(plans[0].ImageSecurity.Fixed).To(Equal(1))
		Expect(plans[0].Staged).NotTo(BeEmpty())
		data, err := os.ReadFile(file)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).To(ContainSubstring("@sha256:"))
		Expect(string(data)).To(HaveSuffix(" AS build\nFROM build\n"))
	})
	It("updates a whole-image ARG default while retaining the FROM expression", func() {
		content := "ARG BASE=example/base:1.0.0\nFROM ${BASE} AS app\n"
		dir := GinkgoT().TempDir()
		file := filepath.Join(dir, "Dockerfile")
		Expect(os.WriteFile(file, []byte(content), 0o600)).To(Succeed())
		candidates, err := discoverDockerfileCandidates(dir)
		Expect(err).NotTo(HaveOccurred())
		Expect(candidates).To(HaveLen(1))
		Expect(candidates[0].Target.FieldLine).To(Equal(1))
	})
	It("updates a version ARG and pins every FROM that uses it", func() {
		content := "ARG VERSION=1.0.0\nFROM example/base:${VERSION}-alpine AS build\nFROM example/base:${VERSION}-alpine AS final\n"
		targets, err := imageupdate.ExtractDockerfileTargets("Dockerfile", content)
		Expect(err).NotTo(HaveOccurred())
		Expect(targets).To(HaveLen(1))
		digest := "sha256:" + strings.Repeat("a", 64)
		result, err := imageupdate.Edit(content, targets[0], "example/base:2.0.0-alpine@"+digest)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.NewContent).To(Equal("ARG VERSION=2.0.0\nFROM example/base:${VERSION}-alpine@" + digest + " AS build\nFROM example/base:${VERSION}-alpine@" + digest + " AS final\n"))
	})
})
