package flux

import (
	"cmp"
	"context"
	"os/exec"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func dockerNodes() string {
	out, _ := exec.Command("docker", "ps", "--all", "--filter", "name=repomap-", "--format", "{{.Names}}").Output()
	return string(out)
}

var _ = Describe("DryRun", Label("integration"), func() {
	DescribeTable("reports what the cluster rejects at its source and deletes the cluster", func(ctx context.Context, provider string) {
		if provider == ClusterKind {
			if err := exec.Command("docker", "info").Run(); err != nil {
				Skip("needs a Docker daemon")
			}
		}
		repo := fixtureRepo(map[string]string{
			"host/bootstrap/kustomization.yaml": "resources: [entry.yaml]\n",
			"host/bootstrap/entry.yaml":         kustomization("app", "host/app", ""),
			"host/app/kustomization.yaml":       "resources: [objects.yaml, release.yaml]\n",
			"host/app/objects.yaml": `apiVersion: v1
kind: Namespace
metadata: {name: web}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: good, namespace: web}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: bad, namespace: web}
dta: {}
---
apiVersion: example.org/v1
kind: Widget
metadata: {name: undefined, namespace: web}
`,
			"host/app/release.yaml": `apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata: {name: chart, namespace: web}
spec:
  interval: 1h
  chart: {spec: {chart: ./chart, sourceRef: {kind: GitRepository, name: infrastructure, namespace: flux-system}}}
  values: {port: not-a-number}
`,
			"chart/Chart.yaml":             "apiVersion: v2\nname: chart\nversion: 1.0.0\n",
			"chart/templates/service.yaml": "apiVersion: v1\nkind: Service\nmetadata: {name: chart}\nspec: {ports: [{port: {{ .Values.port }}}]}\n",
			"crds.yaml": `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: kustomizations.kustomize.toolkit.fluxcd.io}
spec:
  group: kustomize.toolkit.fluxcd.io
  scope: Namespaced
  names: {kind: Kustomization, plural: kustomizations}
  versions: [{name: v1, served: true, storage: true, schema: {openAPIV3Schema: {type: object, x-kubernetes-preserve-unknown-fields: true}}}]
---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: helmreleases.helm.toolkit.fluxcd.io}
spec:
  group: helm.toolkit.fluxcd.io
  scope: Namespaced
  names: {kind: HelmRelease, plural: helmreleases}
  versions: [{name: v2, served: true, storage: true, schema: {openAPIV3Schema: {type: object, x-kubernetes-preserve-unknown-fields: true}}}]
`,
		})
		tools, err := NewTools(nil)
		Expect(err).NotTo(HaveOccurred())
		config := Config{Source: "infrastructure", Targets: []Target{{
			Name: "host", Roots: []string{"host/bootstrap"}, Cluster: provider, Version: "v1.34.0", CRDs: []string{"crds.yaml"}, Namespaces: []string{"flux-system"},
		}}}
		before := dockerNodes()
		report, err := DryRun(ctx, tools, config, config.Targets[0], DryRunOptions{Repo: repo})
		Expect(err).NotTo(HaveOccurred())
		Expect(dockerNodes()).To(Equal(before))
		Expect(report.Cluster).To(Equal(cmp.Or(provider, ClusterAPIServer) + " v1.34.0"))

		found := map[string]string{}
		for _, failure := range report.Failures {
			found[failure.Component+" "+failure.Object] = failure.File
		}
		Expect(found).To(Equal(map[string]string{
			"Kustomization/flux-system/app ConfigMap/web/bad":    "host/app/objects.yaml",
			"Kustomization/flux-system/app Widget/web/undefined": "host/app/objects.yaml",
			"HelmRelease/web/chart Service//chart":               "host/app/release.yaml",
		}))
	},
		Entry("on kube-apiserver by default", ""),
		Entry("on kind", ClusterKind),
	)
})
