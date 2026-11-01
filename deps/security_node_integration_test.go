package deps

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/flanksource/repomap/deps/security"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("native Node security updates", func() {
	DescribeTable("updates registry aliases and stages their owning lockfile", func(manager Manager, catalog bool) {
		root := GinkgoT().TempDir()
		registry := newUpdateRegistry()
		DeferCleanup(registry.Close)
		manifest := `{"name":"example-app","dependencies":{"ui-alias":"npm:acme-ui@^1.0.0"}}`
		dir := root
		lock := "pnpm-lock.yaml"
		if manager == ManagerNPM {
			dir = filepath.Join(root, "packages", "web")
			lock = "package-lock.json"
			writeNodeFixture(root, "package.json", `{"name":"example-workspace","private":true,"workspaces":["packages/*"]}`)
		} else {
			workspace := "packages: ['.']\n"
			if catalog {
				workspace += "catalogs:\n  shared:\n    ui-alias: npm:acme-ui@^1.0.0 # keep catalog comment\n"
				manifest = `{"name":"example-app","dependencies":{"ui-alias":"catalog:shared"}}`
			}
			writeNodeFixture(root, "pnpm-workspace.yaml", workspace)
		}
		writeNodeFixture(dir, "package.json", manifest)
		config := fmt.Sprintf("registry=%s\naudit=false\nfund=false\n", registry.URL)
		if manager == ManagerPNPM {
			config += fmt.Sprintf("store-dir=%s\n", filepath.Join(root, ".tmp", "store"))
		}
		writeNodeFixture(root, ".npmrc", config)
		command := Command{Dir: root, Name: string(manager), Args: []string{"install", "--lockfile-only", "--ignore-scripts"}}
		if manager == ManagerNPM {
			command.Args = []string{"install", "--package-lock-only", "--ignore-scripts"}
		}
		result, err := (ExecRunner{}).Run(context.Background(), command)
		Expect(err).NotTo(HaveOccurred(), result.Stderr)
		writeNodeFixture(root, "notes.txt", "original\n")
		Expect(prepareUpdateTestRepo(root)).To(Succeed())
		writeNodeFixture(root, "notes.txt", "unrelated working change\n")
		opts := UpdateOptions{Security: true, Latest: true, Managers: []Manager{manager}, Repository: "acme/app", AlertSource: alertSourceFunc(func(context.Context, string) ([]security.Alert, error) {
			return []security.Alert{securityAlert(lock, "npm", "acme-ui")}, nil
		})}
		plans, err := Update(context.Background(), dir, opts)
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(HaveLen(1))
		Expect(plans[0].PackageName).To(Equal("acme-ui"))
		Expect(plans[0].NewVersion).To(Equal("2.0.0"))
		Expect(plans[0].Written).To(BeTrue())
		Expect(plans[0].Staged).To(ContainElement(cwdRelativePath(filepath.Join(root, lock))))
		if catalog {
			Expect(readNodeFixture(root, "pnpm-workspace.yaml")).To(ContainSubstring("npm:acme-ui@^2.0.0 # keep catalog comment"))
			Expect(readNodeFixture(dir, "package.json")).To(ContainSubstring("catalog:shared"))
		} else {
			Expect(readNodeFixture(dir, "package.json")).To(ContainSubstring("npm:acme-ui@"))
		}
		Expect(os.ReadFile(filepath.Join(root, "notes.txt"))).To(Equal([]byte("unrelated working change\n")))
		_, err = os.Stat(filepath.Join(root, "node_modules"))
		Expect(os.IsNotExist(err)).To(BeTrue())
	}, Entry("npm workspace alias", ManagerNPM, false), Entry("pnpm direct alias", ManagerPNPM, false), Entry("pnpm named catalog alias", ManagerPNPM, true))
})
