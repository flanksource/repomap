package flux

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("References", func() {
	rendering := func(manifests string) *Rendering {
		objects, err := ParseObjects(manifests)
		Expect(err).NotTo(HaveOccurred())
		return &Rendering{Target: "prod", Components: []*Component{{ID: "Kustomization/flux-system/app", Objects: objects}}}
	}
	missing := func(manifests string) map[string]string {
		out := map[string]string{}
		for _, reference := range References(rendering(manifests)) {
			if reference.Missing {
				out[reference.From+" "+reference.Kind] = reference.To
			}
		}
		return out
	}

	const workload = `apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: shop}
spec:
  template:
    metadata: {labels: {app: web, tier: front}}
    spec:
      serviceAccountName: web
      volumes: [{name: data, persistentVolumeClaim: {claimName: data}}, {name: maybe, secret: {secretName: maybe, optional: true}}]
      containers:
      - name: web
        envFrom: [{configMapRef: {name: settings}}]
        env: [{name: TOKEN, valueFrom: {secretKeyRef: {name: token, key: value}}}]
`

	It("resolves references inside the effective namespace", func() {
		Expect(missing(workload + `---
{apiVersion: v1, kind: ServiceAccount, metadata: {name: web, namespace: shop}}
---
{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: data, namespace: shop}}
---
{apiVersion: v1, kind: ConfigMap, metadata: {name: settings, namespace: shop}}
---
{apiVersion: v1, kind: Secret, metadata: {name: token, namespace: other}}
`)).To(Equal(map[string]string{"Deployment/shop/web k8s.uses_config": "Secret/shop/token"}))
	})

	It("treats a Certificate as the source of its Secret", func() {
		Expect(missing(`apiVersion: v1
kind: Pod
metadata: {name: web, namespace: shop}
spec: {volumes: [{name: tls, secret: {secretName: web-tls}}]}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: web, namespace: shop}
spec: {secretName: web-tls}
`)).To(BeEmpty())
	})

	It("gives objects of a release the release's namespace", func() {
		release := rendering("{apiVersion: v1, kind: Pod, metadata: {name: web}, spec: {serviceAccountName: web}}\n---\n{apiVersion: v1, kind: ServiceAccount, metadata: {name: web}}\n")
		release.Components[0].Namespace = "shop"
		Expect(References(release)).To(Equal([]Reference{{From: "Pod/shop/web", To: "ServiceAccount/shop/web", Kind: RefUsesConfig, Component: "Kustomization/flux-system/app"}}))
	})

	It("locates both ends, and never the file of a Secret", func() {
		repo := GinkgoT().TempDir()
		write(repo, map[string]string{
			"app/pod.yaml":        "# web\napiVersion: v1\nkind: Pod\nmetadata: {name: web, namespace: shop}\n",
			"app/config.yaml":     "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: settings, namespace: shop}\n",
			"app/secret.enc.yaml": "apiVersion: v1\nkind: Secret\nmetadata: {name: token, namespace: shop}\n",
		})
		release := rendering(`{apiVersion: v1, kind: Pod, metadata: {name: web, namespace: shop}, spec: {containers: [{name: web, envFrom: [{configMapRef: {name: settings}}, {secretRef: {name: token}}, {secretRef: {name: gone}}]}]}}
---
{apiVersion: v1, kind: ConfigMap, metadata: {name: settings, namespace: shop}}
---
{apiVersion: v1, kind: Secret, metadata: {name: token, namespace: shop}}
`)
		located, err := LocateReferences(repo, map[string]*Rendering{"prod": release})
		Expect(err).NotTo(HaveOccurred())
		targets := map[string]string{}
		for _, reference := range located["prod"] {
			Expect(reference.From.File).To(Equal("app/pod.yaml"))
			targets[reference.Reference.To] = ""
			if reference.To != nil {
				targets[reference.Reference.To] = reference.To.File
			}
		}
		Expect(targets).To(Equal(map[string]string{"ConfigMap/shop/settings": "app/config.yaml", "Secret/shop/token": "", "Secret/shop/gone": ""}))
	})

	It("matches a Service to workloads by label", func() {
		service := func(selector string) string {
			return "---\n{apiVersion: v1, kind: Service, metadata: {name: web, namespace: shop}, spec: {selector: " + selector + "}}\n"
		}
		Expect(missing(workload + service("{app: web}"))).NotTo(HaveKey("Service/shop/web k8s.selects"))
		Expect(missing(workload + service("{app: api}"))).To(HaveKeyWithValue("Service/shop/web k8s.selects", "pods with app=api in shop"))
	})

	It("follows routes and Flux dependencies", func() {
		Expect(missing(`apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: web, namespace: shop}
spec: {rules: [{backendRefs: [{name: gone, port: 80}]}]}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop}
spec: {rules: [{http: {paths: [{backend: {service: {name: lost}}}]}}]}
---
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata: {name: app, namespace: flux-system}
spec: {dependsOn: [{name: db}], sourceRef: {kind: GitRepository, name: infrastructure}}
---
{apiVersion: source.toolkit.fluxcd.io/v1, kind: GitRepository, metadata: {name: infrastructure, namespace: flux-system}}
`)).To(Equal(map[string]string{
			"HTTPRoute/shop/web k8s.routes_to":              "Service/shop/gone",
			"Ingress/shop/web k8s.routes_to":                "Service/shop/lost",
			"Kustomization/flux-system/app flux.depends_on": "Kustomization/flux-system/db",
		}))
	})
})
