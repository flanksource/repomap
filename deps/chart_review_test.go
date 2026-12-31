package deps

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Chart source review", func() {
	var dir string
	write := func(name, content string) {
		file := filepath.Join(dir, name)
		Expect(os.MkdirAll(filepath.Dir(file), 0755)).To(Succeed())
		Expect(os.WriteFile(file, []byte(content), 0644)).To(Succeed())
	}
	BeforeEach(func() {
		dir = filepath.Join(GinkgoT().TempDir(), "chart")
		write("Chart.yaml", "apiVersion: v2\nname: app\nversion: 1.0.0\n")
	})

	It("uses dependency helpers without collecting subchart manifests", func() {
		write("charts/common/Chart.yaml", "apiVersion: v2\nname: common\nversion: 1.0.0\n")
		write("charts/common/templates/_helpers.tpl", `{{ define "common.image" }}acme/app:1{{ end }}`)
		write("charts/common/templates/pod.yaml", "image: acme/child:1")
		write("templates/app.yaml", `image: {{ include "common.image" . }}`)
		nodes, warnings := chartImageNodes(dir, dir)
		Expect(warnings).To(BeEmpty())
		Expect(nodes).To(HaveExactElements(HaveField("Source", "acme/app:1")))
	})

	It("keeps distinct namespaces and both rendered tag variants", func() {
		write("templates/app.yaml", "image: busybox:1\nimage: acme/ui\n{{ if true }}image: acme/busybox:1{{ end }}\nimage: acme/ui:{{ 2 }}")
		nodes, warnings := chartImageNodes(dir, dir)
		Expect(warnings).To(BeEmpty())
		Expect(nodes).To(HaveLen(4))
		Expect(isSameImage("docker.io/library/busybox:1", "busybox:1")).To(BeTrue())
		Expect(isSameImage("registry.example.org/acme/ui:1", "acme/ui:1")).To(BeFalse())
	})

	It("renders actions before the key and follows links inside the chart", func() {
		write("data", "acme/app:1")
		Expect(os.Symlink("data", filepath.Join(dir, "alias"))).To(Succeed())
		write("templates/app.yaml", `{{ if true }}image: {{ .Files.Get "alias" }}{{ end }}`)
		nodes, warnings := chartImageNodes(dir, dir)
		Expect(warnings).To(BeEmpty())
		Expect(nodes).To(HaveExactElements(HaveField("Source", "acme/app:1")))
	})

	DescribeTable("rejects links outside the chart", func(name string) {
		write("templates/app.yaml", "image: acme/app:{{ 1 }}")
		write("../outside", "fixture")
		link := filepath.Join(dir, name)
		Expect(os.MkdirAll(filepath.Dir(link), 0755)).To(Succeed())
		Expect(os.Symlink(filepath.Join(dir, "../outside"), link)).To(Succeed())
		_, err := renderedImages(dir)
		Expect(err).To(MatchError(ContainSubstring("outside chart")))
	}, Entry("root", "alias"), Entry("vendored", "charts/common/alias"))

	It("stops oversized renders and retains static images", func() {
		write("values.yaml", "image: busybox:1")
		write("templates/app.yaml", `image: {{ range until 192 }}{{ repeat 1048576 "a" }}{{ end }}`)
		nodes, warnings := chartImageNodes(dir, dir)
		Expect(warnings).To(HaveLen(1))
		Expect(warnings[0].Message).To(ContainSubstring("limit"))
		Expect(nodes).To(HaveExactElements(HaveField("Source", "busybox:1")))
	})

	It("accepts go-import subdirectories only for matching Git prefixes", func() {
		meta := `<meta name="go-import" content="gitlab.com/team/api git https://gitlab.com/team/api.git client">`
		Expect(goImport(meta, "gitlab.com/team/api/client")).To(Equal("https://gitlab.com/team/api"))
		Expect(goImport(meta, "gitlab.com/team/api2")).To(BeEmpty())
		Expect(goImport(strings.Replace(meta, " git ", " hg ", 1), "gitlab.com/team/api")).To(BeEmpty())
	})

	DescribeTable("classifies wrapped registry responses", func(status int) {
		cache := &diskCache{root: GinkgoT().TempDir(), now: time.Now, labels: fakeLabels{fn: func(string) (string, map[string]string, error) {
			return "", nil, fmt.Errorf("manifest: %w", &transport.Error{StatusCode: status})
		}}}
		_, err := cache.ImageConfig(context.Background(), "acme/ui:1")
		Expect(err).To(HaveOccurred())
		Expect(isNotFound(err)).To(Equal(status == http.StatusNotFound))
	}, Entry("missing", 404), Entry("unauthorized", 401), Entry("unavailable", 503))
})
