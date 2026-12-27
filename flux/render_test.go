package flux

import (
	"context"
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const ksHeader = "apiVersion: kustomize.toolkit.fluxcd.io/v1\nkind: Kustomization\n"

func kustomization(name, path, extra string) string {
	return ksHeader + "metadata: {name: " + name + ", namespace: flux-system}\nspec:\n  path: " + path +
		"\n  prune: false\n  interval: 1m\n  sourceRef: {kind: GitRepository, name: infrastructure}\n" + extra + "---\n"
}

// fixtureRepo is a git repository whose host cluster also deploys to a child.
func fixtureRepo(files map[string]string) string {
	GinkgoHelper()
	dir := GinkgoT().TempDir()
	write(dir, files)
	for _, args := range [][]string{{"init", "--quiet"}, {"add", "--all"}} {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))
	}
	return dir
}

var fixtureConfig = Config{Source: "infrastructure", Targets: []Target{
	{Name: "host", Roots: []string{"host/bootstrap"}, Cluster: "kind", Version: "v1.34.0"},
	{Name: "child", Parent: "host", KubeConfig: "vc-child", Cluster: "kind", Version: "v1.34.0"},
}}

var _ = Describe("Render", Label("integration"), func() {
	var tools *Tools
	BeforeEach(func() {
		var err error
		tools, err = NewTools(nil)
		Expect(err).NotTo(HaveOccurred())
	})

	It("follows Kustomizations to each cluster, generates missing kustomizations and redacts Secrets", func(ctx context.Context) {
		repo := fixtureRepo(map[string]string{
			"host/bootstrap/kustomization.yaml": "resources: [entry.yaml]\n",
			"host/bootstrap/entry.yaml":         kustomization("entry", "host/entry", ""),
			"host/entry/app.yaml":               kustomization("app", "./host/app", "  targetNamespace: web\n") + kustomization("guest", "guest", "  kubeConfig: {secretRef: {name: vc-child}}\n"),
			"host/app/secret.yaml":              encryptedSecret,
			"guest/config.yaml":                 "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: guest, namespace: default}\n",
		})
		renderings, err := Render(ctx, tools, fixtureConfig, repo, "", fixtureConfig.Targets[0])
		Expect(err).NotTo(HaveOccurred())

		ids := func(target string) map[string][]string {
			out := map[string][]string{}
			for _, component := range renderings[target].Components {
				Expect(component.Error).To(BeEmpty())
				out[component.ID] = []string{}
				for _, object := range component.Objects {
					out[component.ID] = append(out[component.ID], object.ID())
				}
			}
			return out
		}
		Expect(ids("host")).To(Equal(map[string][]string{
			"Root//host/bootstrap":            {"Kustomization/flux-system/entry"},
			"Kustomization/flux-system/entry": {"Kustomization/flux-system/app", "Kustomization/flux-system/guest"},
			"Kustomization/flux-system/app":   {"Secret/web/pull"},
		}))
		Expect(ids("child")).To(Equal(map[string][]string{"Kustomization/flux-system/guest": {"ConfigMap/default/guest"}}))
		data, err := MarshalObjects(renderings["host"].Components[2].Objects)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).NotTo(ContainSubstring("ENC["))
		Expect(string(data)).NotTo(ContainSubstring("sops"))
	})

	It("renders a release that needs a live cluster with the values of its exception", func(ctx context.Context) {
		repo := fixtureRepo(map[string]string{
			"host/bootstrap/release.yaml": `apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata: {name: chart, namespace: web}
spec:
  interval: 1h
  chart: {spec: {chart: ./chart, sourceRef: {kind: GitRepository, name: infrastructure, namespace: flux-system}}}
  values: {store: {create: true, size: 5}}
`,
			"host/bootstrap/kustomization.yaml": "resources: [release.yaml]\n",
			"chart/Chart.yaml":                  "apiVersion: v2\nname: chart\nversion: 1.0.0\n",
			"chart/templates/config.yaml": `{{ if .Values.store.create }}{{ fail "requires cluster access" }}{{ end }}
apiVersion: v1
kind: ConfigMap
metadata: {name: chart}
data: {size: "{{ .Values.store.size }}", aggregated: "{{ .Capabilities.APIVersions.Has "apiregistration.k8s.io/v1" }}"}
`,
		})
		config := fixtureConfig
		config.Targets = config.Targets[:1]
		config.Exceptions = []Exception{{Match: "HelmRelease/web/chart", Reason: "needs a cluster", Values: map[string]any{"store": map[string]any{"create": false}}}}
		renderings, err := Render(ctx, tools, config, repo, "", config.Targets[0])
		Expect(err).NotTo(HaveOccurred())
		Expect(renderings["host"].Failed()).NotTo(HaveOccurred())
		release := renderings["host"].Components[1]
		Expect(release.Changed).To(Equal("needs a cluster"))
		Expect(release.Objects).To(HaveLen(1))
		Expect(release.Objects[0]["data"]).To(Equal(map[string]any{"size": "5", "aggregated": "true"}))
	})

	It("names the component for a missing path and for two definitions of one Kustomization", func(ctx context.Context) {
		repo := fixtureRepo(map[string]string{
			"host/bootstrap/kustomization.yaml": "resources: [entry.yaml]\n",
			"host/bootstrap/entry.yaml":         kustomization("entry", "host/entry", ""),
			"host/entry/gone.yaml":              kustomization("gone", "host/gone", "") + kustomization("loop", "host/loop", ""),
			"host/loop/loop.yaml":               strings.ReplaceAll(kustomization("loop", "host/other", ""), "infrastructure", "private"),
			"host/other/config.yaml":            "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: other, namespace: default}\n",
		})
		config := fixtureConfig
		config.Targets = config.Targets[:1]
		config.Exceptions = []Exception{{Match: "GitRepository/flux-system/private", Reason: "private"}}
		renderings, err := Render(ctx, tools, config, repo, "", config.Targets[0])
		Expect(err).NotTo(HaveOccurred())
		Expect(renderings["host"].Failed()).To(MatchError(And(
			ContainSubstring("Kustomization/flux-system/gone: path host/gone does not exist"),
			// An exception for the source leaves the conflict visible.
			ContainSubstring("Kustomization/flux-system/entry and Kustomization/flux-system/loop both declare Kustomization/flux-system/loop"),
		)))
	})
})
