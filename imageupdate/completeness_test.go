package imageupdate

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func fixture(name string) string {
	GinkgoHelper()
	data, err := os.ReadFile(filepath.Join("testdata", "manifests", name))
	Expect(err).NotTo(HaveOccurred())
	return string(data)
}

var _ = Describe("discovery completeness", func() {
	It("keeps a HelmRelease without a version, anchored on its chart name and marked as not editable", func() {
		result := DiscoverTargets(map[string]string{"crds.yaml": fixture("helmrelease-no-version.yaml")}, "")

		Expect(result.Failures).To(BeEmpty())
		Expect(result.Targets).To(HaveLen(1))
		target := result.Targets[0]
		Expect(target.ChartName).To(Equal("mission-control-crds"))
		Expect(target.RepoURL).To(Equal("https://stefanprodan.github.io/podinfo"))
		Expect(target.CurrentValue).To(BeEmpty())
		Expect(target.UnresolvedReason).To(ContainSubstring("no version"))
		line, text := target.Anchor()
		Expect(line).To(Equal(9))
		Expect(text).To(Equal("mission-control-crds"))

		_, err := Edit(fixture("helmrelease-no-version.yaml"), target, "1.2.3")
		Expect(err).To(MatchError(ContainSubstring("no version")))
	})

	It("reads images from init containers, Jobs, CronJobs and Pods", func() {
		targets, err := ExtractTargets("pods.yaml", fixture("pod-templates.yaml"))
		Expect(err).NotTo(HaveOccurred())

		type image struct {
			value, path string
			line        int
		}
		var images []image
		for _, target := range targets {
			images = append(images, image{target.CurrentValue, target.FieldJSONPath, target.FieldLine})
		}
		Expect(images).To(ConsistOf(
			image{"example/migrate:1.0.0", "$.spec.template.spec.initContainers[0].image", 10},
			image{"example/web:2.0.0", "$.spec.template.spec.containers[0].image", 13},
			image{"example/seed:3.0.0", "$.spec.template.spec.containers[0].image", 24},
			image{"example/wait:4.0.0", "$.spec.jobTemplate.spec.template.spec.initContainers[0].image", 37},
			image{"example/backup:5.0.0", "$.spec.jobTemplate.spec.template.spec.containers[0].image", 40},
			image{"example/shell:6.0.0", "$.spec.containers[0].image", 49},
		))
	})

	It("reports an unparseable document and still returns the others in the file", func() {
		content := fixture("helmrelease.yaml") + "---\nkind: Deployment\nmetadata: {name: broken\n"
		result := DiscoverTargets(map[string]string{"mixed.yaml": content}, "")

		Expect(result.Targets).To(HaveLen(1))
		Expect(result.Failures).To(HaveLen(1))
		Expect(result.Failures[0].File).To(Equal("mixed.yaml"))
		Expect(result.Failures[0].Message).To(ContainSubstring("line 24"))
	})
})
