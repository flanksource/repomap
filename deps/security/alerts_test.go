package security

import (
	"encoding/json"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestSecurity(t *testing.T) { RegisterFailHandler(Fail); RunSpecs(t, "Dependabot security") }

var _ = Describe("advisory version validation", func() {
	var alert Alert
	BeforeEach(func() {
		Expect(json.Unmarshal([]byte(`{"number":1,"dependency":{"package":{"ecosystem":"npm","name":"example-lib"}},"security_advisory":{"ghsa_id":"GHSA-example","vulnerabilities":[{"package":{"ecosystem":"npm","name":"example-lib"},"vulnerable_version_range":">= 2.0.0, < 2.0.5"}]},"security_vulnerability":{"package":{"ecosystem":"npm","name":"example-lib"},"vulnerable_version_range":"< 1.2.3"}}`), &alert)).To(Succeed())
	})
	It("rejects vulnerable versions on every affected release line", func() {
		Expect(Validate("1.2.0", []Alert{alert})).To(HaveOccurred())
		Expect(Validate("2.0.1", []Alert{alert})).To(HaveOccurred())
		Expect(Validate("2.0.5", []Alert{alert})).To(Succeed())
	})
	It("refuses unverifiable versions and ranges", func() {
		Expect(Validate("main", []Alert{alert})).To(HaveOccurred())
		alert.Vulnerability.Range = "invalid"
		Expect(Validate("3.0.0", []Alert{alert})).To(HaveOccurred())
	})
})
