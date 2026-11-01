package gitstage

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("symlinked checkout staging", func() {
	It("stages updater changes and generated paths through a directory alias", func() {
		parent := GinkgoT().TempDir()
		root := filepath.Join(parent, "repo")
		alias := filepath.Join(parent, "alias")
		Expect(os.MkdirAll(root, 0o755)).To(Succeed())
		Expect(os.Symlink(root, alias)).To(Succeed())
		ctx := context.Background()
		_, err := runGit(ctx, root, "", nil, "init", "--quiet")
		Expect(err).NotTo(HaveOccurred())
		file := filepath.Join(alias, "example.txt")
		Expect(os.WriteFile(file, []byte("before\n"), 0o600)).To(Succeed())
		_, err = runGit(ctx, root, "", nil, "add", "--", "example.txt")
		Expect(err).NotTo(HaveOccurred())
		session, err := Begin(ctx, alias, []string{file, filepath.Join(alias, "generated", "lock.txt")})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(session.Close()).To(Succeed()) })
		Expect(os.WriteFile(file, []byte("after\n"), 0o600)).To(Succeed())
		Expect(os.MkdirAll(filepath.Join(alias, "generated"), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(alias, "generated", "lock.txt"), []byte("generated\n"), 0o600)).To(Succeed())
		paths, err := session.Stage(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(paths).To(Equal([]string{"example.txt", "generated/lock.txt"}))
	})
})
