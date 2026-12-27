package flux

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/repomap/kubernetes"
)

func parse(content string) []Object {
	GinkgoHelper()
	objects, err := ParseObjects(content)
	Expect(err).NotTo(HaveOccurred())
	return objects
}

func write(dir string, files map[string]string) {
	GinkgoHelper()
	for name, content := range files {
		Expect(writeFile(filepath.Join(dir, name), []byte(content))).To(Succeed())
	}
}

const encryptedSecret = `apiVersion: v1
kind: Secret
metadata: {name: pull, namespace: app}
data:
  .dockerconfigjson: ENC[AES256_GCM,data:abc,type:str]
  password: ENC[AES256_GCM,data:abc,type:str]
stringData:
  url: ENC[AES256_GCM,data:abc,type:str]
sops:
  version: 3.9.1
`

var _ = Describe("SOPS", func() {
	It("replaces encrypted values with placeholders the API server accepts", func() {
		secret := redact(parse(encryptedSecret)[0])
		Expect(secret).To(Equal(Object{
			"apiVersion": "v1", "kind": "Secret",
			"metadata": map[string]any{"name": "pull", "namespace": "app"},
			"data": map[string]any{
				".dockerconfigjson": base64.StdEncoding.EncodeToString([]byte(`{"auths":{}}`)),
				"password":          base64.StdEncoding.EncodeToString([]byte("placeholder")),
			},
			"stringData": map[string]any{"url": "placeholder"},
		}))
	})

	It("removes a document that encrypts its own kind and says so", func() {
		dir := GinkgoT().TempDir()
		write(dir, map[string]string{
			"plain.yaml": "kind: ConfigMap\n",
			"all.yaml":   "apiVersion: ENC[a]\nkind: ENC[b]\nsops:\n  version: 1\n",
		})
		notices, err := redactTree(dir)
		Expect(err).NotTo(HaveOccurred())
		Expect(notices).To(ConsistOf(ContainSubstring("all.yaml")))
		content, err := os.ReadFile(filepath.Join(dir, "all.yaml"))
		Expect(err).NotTo(HaveOccurred())
		Expect(content).To(BeEmpty())
	})

	It("lists readable Secrets by key name only", func() {
		dir := GinkgoT().TempDir()
		write(dir, map[string]string{
			"encrypted.yaml": encryptedSecret,
			"plain.yaml":     "kind: ConfigMap\napiVersion: v1\n---\napiVersion: v1\nkind: Secret\nmetadata: {name: aws}\ndata: {creds: aHVudGVyMg==}\n",
			"empty.yaml":     "apiVersion: v1\nkind: Secret\nmetadata: {name: empty}\n",
		})
		Expect(PlainSecrets(dir)).To(Equal([]PlainSecret{{File: "plain.yaml", Line: 4, Name: "aws", Keys: []string{"creds"}}}))
	})
})

var _ = Describe("Config", func() {
	valid := func() Config {
		return Config{Source: "infrastructure", Targets: []Target{
			{Name: "host", Roots: []string{"clusters/host"}, Cluster: "kind", Version: "v1.33.0"},
			{Name: "child", Parent: "host", KubeConfig: "vc-child", Cluster: "kind", Version: "v1.33.0"},
		}}
	}

	It("accepts a host and a child target", func() {
		Expect(valid().Validate()).To(Succeed())
	})

	DescribeTable("rejects", func(change func(*Config), message string) {
		config := valid()
		change(&config)
		Expect(config.Validate()).To(MatchError(ContainSubstring(message)))
	},
		Entry("no targets", func(c *Config) { c.Targets = nil }, "no flux.targets"),
		Entry("an unknown provider", func(c *Config) { c.Targets[0].Cluster = "gke" }, "expected kube-apiserver, kind or k3d"),
		Entry("an unknown parent", func(c *Config) { c.Targets[1].Parent = "other" }, "must be a target with roots"),
		Entry("an exception without a reason", func(c *Config) { c.Exceptions = []Exception{{Match: "HelmRelease/a/b"}} }, "needs a reason"),
		Entry("an exception that is not an object ID", func(c *Config) { c.Exceptions = []Exception{{Match: "b", Reason: "x"}} }, "Kind/namespace/name"),
	)

	It("limits an exception to its target", func() {
		config := valid()
		config.Exceptions = []Exception{{Target: "child", Match: "HelmRelease/app/*", Reason: "private"}}
		Expect(config.exception("child", "HelmRelease/app/web")).NotTo(BeNil())
		Expect(config.exception("host", "HelmRelease/app/web")).To(BeNil())
	})
})

var _ = Describe("Helm values", func() {
	item := func(release string, objects string) workItem {
		return workItem{home: &plane{objects: parse(objects)}, object: parse(release)[0]}
	}

	It("merges valuesFrom in order, then the inline values", func() {
		r := &renderer{}
		values, err := r.values(item(`
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata: {name: web, namespace: app}
spec:
  valuesFrom:
    - {kind: ConfigMap, name: base}
    - {kind: Secret, name: creds, valuesKey: password, targetPath: auth.password}
    - {kind: ConfigMap, name: absent, optional: true}
  values: {image: {tag: inline}}
`, `
apiVersion: v1
kind: ConfigMap
metadata: {name: base, namespace: app}
data: {values.yaml: "image: {repo: base, tag: base}"}
---
apiVersion: v1
kind: Secret
metadata: {name: creds, namespace: app}
data: {password: cGxhY2Vob2xkZXI=}
`))
		Expect(err).NotTo(HaveOccurred())
		Expect(values).To(Equal(map[string]any{
			"image": map[string]any{"repo": "base", "tag": "inline"},
			"auth":  map[string]any{"password": "placeholder"},
		}))
	})

	It("fails when a required reference is missing", func() {
		_, err := (&renderer{}).values(item("kind: HelmRelease\nmetadata: {name: web, namespace: app}\nspec: {valuesFrom: [{kind: ConfigMap, name: gone}]}", ""))
		Expect(err).To(MatchError(ContainSubstring("ConfigMap app/gone")))
	})

	DescribeTable("names releases as helm-controller does", func(spec, want string) {
		Expect(releaseName(parse("metadata: {name: web}\nspec: " + spec)[0])).To(Equal(want))
	},
		Entry("the object name", "{}", "web"),
		Entry("prefixed by the target namespace", "{targetNamespace: app}", "app-web"),
		Entry("shortened with a hash over 53 characters", "{releaseName: "+strings.Repeat("a", 60)+"}", strings.Repeat("a", 40)+"-11ee391211c6"),
		Entry("explicitly", "{releaseName: other, targetNamespace: app}", "other"),
	)
})

var _ = Describe("Diff", func() {
	It("reports added, deleted and modified objects by field, without values", func() {
		rendering := func(manifests string) *Rendering {
			return &Rendering{Components: []*Component{{ID: "Kustomization/flux-system/app", Objects: parse(manifests)}}}
		}
		changes := compare("host",
			rendering("kind: Service\nmetadata: {name: old, namespace: app}\n---\nkind: Deployment\nmetadata: {name: web, namespace: app}\nspec: {replicas: 1, paused: true}"),
			rendering("kind: Service\nmetadata: {name: new, namespace: app}\n---\nkind: Deployment\nmetadata: {name: web, namespace: app}\nspec: {replicas: 2, paused: true}"))
		Expect(changes).To(Equal([]Change{
			{Target: "host", Component: "Kustomization/flux-system/app", Object: "Deployment/app/web", Type: kubernetes.SourceChangeTypeModified, Severity: kubernetes.ChangeSeverityMedium, Fields: []string{"spec.replicas"}},
			{Target: "host", Component: "Kustomization/flux-system/app", Object: "Service/app/new", Type: kubernetes.SourceChangeTypeAdded, Severity: kubernetes.ChangeSeverityLow},
			{Target: "host", Component: "Kustomization/flux-system/app", Object: "Service/app/old", Type: kubernetes.SourceChangeTypeDeleted, Severity: kubernetes.ChangeSeverityHigh},
		}))
	})
})

var _ = Describe("k3s config", func() {
	It("lists the values of each flag", func() {
		Expect(k3sConfig([]byte("write-kubeconfig-mode: \"0600\"\ndisable: [traefik]\nkube-apiserver-arg:\n  - feature-gates=A=true,B=true\n  - runtime-config=x/v1=true\n"))).To(Equal(map[string][]string{
			"disable":               {"traefik"},
			"kube-apiserver-arg":    {"feature-gates=A=true,B=true", "runtime-config=x/v1=true"},
			"write-kubeconfig-mode": {"0600"},
		}))
	})
})

var _ = Describe("bisect", func() {
	objects := func(n int) []Object {
		var out []Object
		for i := range n {
			out = append(out, Object{"metadata": map[string]any{"name": fmt.Sprint(i)}})
		}
		return out
	}

	It("finds each rejected object in few requests", func() {
		requests := 0
		found, err := bisect(objects(128), func(batch []Object) (string, error) {
			requests++
			for _, object := range batch {
				if object.Name() == "5" || object.Name() == "99" {
					return "bad", nil
				}
			}
			return "", nil
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(HaveLen(2))
		Expect(found[0].object.Name()).To(Equal("5"))
		Expect(found[1].object.Name()).To(Equal("99"))
		Expect(requests).To(BeNumerically("<", 32))
	})

	It("reports objects that are only rejected together", func() {
		found, err := bisect(objects(2), func(batch []Object) (string, error) {
			if len(batch) == 2 {
				return "conflict", nil
			}
			return "", nil
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(Equal([]rejected{{nil, "conflict"}}))
	})

	It("stops when the cluster cannot be asked", func() {
		_, err := bisect(objects(4), func([]Object) (string, error) { return "", errors.New("unreachable") })
		Expect(err).To(MatchError("unreachable"))
	})
})
