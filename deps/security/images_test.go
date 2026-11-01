package security

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("container security reports", func() {
	It("accepts partial remediation and reports remaining vulnerabilities", func() {
		fixed := ImageVulnerability{ID: "CVE-example-fixed", Package: "example-lib"}
		unfixed := ImageVulnerability{ID: "CVE-example-unfixed", Package: "other-lib"}
		change, err := CompareImages(ImageReport{Vulnerabilities: []ImageVulnerability{fixed, unfixed}}, ImageReport{Vulnerabilities: []ImageVulnerability{unfixed}})
		Expect(err).NotTo(HaveOccurred())
		Expect(change.Fixed).To(Equal(1))
		Expect(change.Remaining).To(Equal(1))
	})
	It("rejects newly introduced vulnerabilities", func() {
		_, err := CompareImages(ImageReport{Vulnerabilities: []ImageVulnerability{{ID: "CVE-old", Package: "lib"}}}, ImageReport{Vulnerabilities: []ImageVulnerability{{ID: "CVE-new", Package: "lib"}}})
		Expect(err).To(HaveOccurred())
	})
	It("requires a valid scanner report and an immutable image digest", func() {
		_, err := parseImageReport("example/base:1.0.0", `{}`)
		Expect(err).To(HaveOccurred())
		payload := `{"SchemaVersion":2,"ArtifactType":"container_image","Metadata":{"RepoDigests":["example/base@sha256:` + strings.Repeat("a", 64) + `"]},"Results":[]}`
		report, err := parseImageReport("example/base:1.0.0", payload)
		Expect(err).NotTo(HaveOccurred())
		Expect(report.DigestReference).To(ContainSubstring("@sha256:"))
	})
})
