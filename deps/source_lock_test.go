package deps

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Dependency source selection", func() {
	It("keeps lookup results when an earlier duplicate already has a location", func() {
		first := NewNode(ManagerNPM, "lib", "1")
		first.Location = &Location{}
		second := NewNode(ManagerNPM, "lib", "1")
		for _, field := range []*string{&second.Repository, &second.RepositoryError} {
			*field = "result"
			flat, _, _ := flatten([]*Node{first, second}, nil)
			Expect(flat[0].Repository).To(Equal(second.Repository))
			Expect(flat[0].RepositoryError).To(Equal(second.RepositoryError))
			*field = ""
		}
	})

	It("only resolves declared entries in a hoisted v1 lock", func() {
		dir := GinkgoT().TempDir()
		lock := filepath.Join(dir, "package-lock.json")
		Expect(os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"dependencies":{"app":"1"}}`), 0644)).To(Succeed())
		Expect(os.WriteFile(lock, []byte(`{"lockfileVersion":1,"dependencies":{"app":{"version":"1"},"other":{"version":"2"}}}`), 0644)).To(Succeed())
		cache := &memCache{blobs: map[string][]byte{npmRegistry + "/app/latest": []byte(`{"repository":"acme/app"}`)}}
		result, err := Scan(context.Background(), dir, Options{
			Managers: []Manager{ManagerNPM}, Flat: true, Sources: true, remote: remoteDepsFromCache(cache),
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Warnings).To(BeEmpty())
		Expect(result.Nodes).To(ContainElement(HaveField("Repository", "https://github.com/acme/app")))
	})

	It("retains custom registry and Git origins across pnpm snapshots", func() {
		lock := filepath.Join(GinkgoT().TempDir(), "pnpm-lock.yaml")
		Expect(os.WriteFile(lock, []byte(`importers:
  .:
    dependencies:
      app: {version: '1.0.0(peer@2)'}
      fork: {version: '2.0.0'}
      private: {version: '1.0.0'}
      ssh: {version: 'git+ssh://git@github.com/acme/ssh.git#abc'}
packages:
  app@1.0.0:
    resolution: {tarball: 'https://packages.example.com/npm/app/-/app-1.0.0.tgz'}
  fork@2.0.0:
    resolution: {type: git, repo: 'git+ssh://git@github.com/acme/fork.git'}
  private@1.0.0:
    resolution: {registry: 'https://packages.example.com/npm/'}
snapshots:
  app@1.0.0(peer@2): {}
  fork@2.0.0: {}
  private@1.0.0: {}
  ssh@git+ssh://git@github.com/acme/ssh.git#abc: {}
`), 0644)).To(Succeed())
		root, err := parsePNPMLock(lock)
		Expect(err).NotTo(HaveOccurred())
		cache := &memCache{blobs: map[string][]byte{
			"https://packages.example.com/npm/app/latest":     []byte(`{"repository":"acme/app"}`),
			"https://packages.example.com/npm/private/latest": []byte(`{"repository":"acme/private"}`),
			npmRegistry + "/app/latest":                       []byte(`{"repository":"public/app"}`),
			npmRegistry + "/fork/latest":                      []byte(`{"repository":"public/fork"}`),
		}}
		Expect(resolveSources(context.Background(), []*Node{root}, remoteDepsFromCache(cache))).To(BeEmpty())
		Expect(root.Children[0].Children).To(HaveExactElements(
			HaveField("Repository", "https://github.com/acme/app"),
			HaveField("Repository", "https://github.com/acme/fork"),
			HaveField("Repository", "https://github.com/acme/private"),
			HaveField("Repository", "https://github.com/acme/ssh"),
		))
	})
})
