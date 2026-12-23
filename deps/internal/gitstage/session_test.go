package gitstage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestGitStage(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Updater Git staging")
}

var _ = Describe("staging the updater delta", func() {
	var dir string
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))
		return string(out)
	}
	write := func(name, content string) {
		Expect(os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)).To(Succeed())
	}
	begin := func(paths ...string) *Session {
		s, err := Begin(context.Background(), dir, paths)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(s.Close()).To(Succeed()) })
		return s
	}
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		git("init", "--quiet")
		write("package.json", "name=original\n\n\n\n\nversion=1\n")
		git("add", "--", "package.json")
	})
	It("preserves staged and unstaged edits in the same file", func() {
		write("package.json", "name=staged\n\n\n\n\nversion=1\n")
		git("add", "--", "package.json")
		write("package.json", "name=unstaged\n\n\n\n\nversion=1\n")
		s := begin("package.json")
		write("package.json", "name=unstaged\n\n\n\n\nversion=2\n")
		Expect(s.Stage(context.Background())).To(Equal([]string{"package.json"}))
		Expect(git("show", ":package.json")).To(Equal("name=staged\n\n\n\n\nversion=2\n"))
		Expect(os.ReadFile(filepath.Join(dir, "package.json"))).To(Equal([]byte("name=unstaged\n\n\n\n\nversion=2\n")))
	})
	It("publishes a successful disjoint patch when another group conflicts", func() {
		write("other.txt", "original\n")
		git("add", "--", "other.txt")
		write("package.json", "name=original\n\n\n\n\nversion=user\n")
		bad := begin("package.json")
		good := begin("other.txt")
		write("package.json", "name=original\n\n\n\n\nversion=updater\n")
		write("other.txt", "updated\n")
		results := Publish(context.Background(), []*Session{bad, good})
		Expect(results[0].Error).To(HaveOccurred())
		Expect(results[1].Error).NotTo(HaveOccurred())
		Expect(results[1].Paths).To(Equal([]string{"other.txt"}))
		Expect(git("show", ":other.txt")).To(Equal("updated\n"))
		Expect(git("show", ":package.json")).To(ContainSubstring("version=1"))
	})
	It("leaves the real index byte-identical on conflicting changes", func() {
		write("package.json", "name=original\n\n\n\n\nversion=user\n")
		s := begin("package.json")
		original, err := os.ReadFile(filepath.Join(dir, ".git/index"))
		Expect(err).NotTo(HaveOccurred())
		write("package.json", "name=original\n\n\n\n\nversion=updater\n")
		_, err = s.Stage(context.Background())
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("git diff -- 'package.json'"))
		Expect(err.Error()).To(ContainSubstring("git diff --cached -- 'package.json'"))
		Expect(err.Error()).To(ContainSubstring("git add -p -- 'package.json'"))
		Expect(err.Error()).To(ContainSubstring("does not stage updates already at the selected version"))
		Expect(os.ReadFile(filepath.Join(dir, ".git/index"))).To(Equal(original))
	})
	It("names the conflicting file and includes the entire unstaged group in the review", func(ctx SpecContext) {
		write("package-lock.json", "version=1\n")
		git("add", "--", "package-lock.json")
		write("package-lock.json", "version=user\n")
		s := begin("package.json", "package-lock.json")
		write("package.json", "name=original\n\n\n\n\nversion=2\n")
		write("package-lock.json", "version=2\n")
		_, err := s.Stage(ctx)
		Expect(err).To(MatchError(HavePrefix("The update overlaps existing edits in package-lock.json.")))
		Expect(err.Error()).To(ContainSubstring("git diff -- 'package-lock.json' 'package.json'"))
		Expect(errors.Unwrap(err)).To(MatchError(ContainSubstring("git apply")))
	})
	It("keeps the Git diagnostic when the trial index has no conflicts", func(ctx SpecContext) {
		s := begin("package.json")
		cause := errors.New("git apply failed to lock the index")
		err := s.stagingFailure(ctx, s.index, []string{"package.json"}, cause)
		Expect(errors.Is(err, cause)).To(BeTrue())
		Expect(err.Error()).To(HavePrefix(cause.Error() + "\nYour staged changes are intact."))
	})
	It("stages newly generated files and deletions", func() {
		s := begin("package.json", "pnpm-lock.yaml")
		Expect(os.Remove(filepath.Join(dir, "package.json"))).To(Succeed())
		write("pnpm-lock.yaml", "lockfileVersion: '9.0'\n")
		Expect(s.Stage(context.Background())).To(Equal([]string{"package.json", "pnpm-lock.yaml"}))
		Expect(git("ls-files")).To(Equal("pnpm-lock.yaml\n"))
	})
	It("refuses to replace an index changed by another process", func() {
		s := begin("package.json")
		write("other.txt", "another agent\n")
		git("add", "--", "other.txt")
		original, err := os.ReadFile(filepath.Join(dir, ".git/index"))
		Expect(err).NotTo(HaveOccurred())
		write("package.json", "name=original\n\n\n\n\nversion=2\n")
		_, err = s.Stage(context.Background())
		Expect(err).To(MatchError(ContainSubstring("index changed")))
		Expect(os.ReadFile(filepath.Join(dir, ".git/index"))).To(Equal(original))
	})
	It("rejects pre-existing untracked targets before mutation", func() {
		write("pnpm-lock.yaml", "user content\n")
		_, err := Begin(context.Background(), dir, []string{"pnpm-lock.yaml"})
		Expect(err).To(MatchError(ContainSubstring("untracked")))
	})
	It("stages binary content and executable mode changes", func() {
		Expect(os.WriteFile(filepath.Join(dir, "binary.dat"), []byte{0, 1, 2, 3}, 0o644)).To(Succeed())
		git("add", "--", "binary.dat")
		s := begin("binary.dat", "package.json")
		Expect(os.WriteFile(filepath.Join(dir, "binary.dat"), []byte{0, 1, 2, 4}, 0o644)).To(Succeed())
		Expect(os.Chmod(filepath.Join(dir, "package.json"), 0o755)).To(Succeed())
		Expect(s.Stage(context.Background())).To(Equal([]string{"binary.dat", "package.json"}))
		Expect([]byte(git("show", ":binary.dat"))).To(Equal([]byte{0, 1, 2, 4}))
		Expect(git("ls-files", "--stage", "--", "package.json")).To(HavePrefix("100755 "))
	})
	It("rejects unmerged targets before mutation", func() {
		hash := git("hash-object", "package.json")
		cmd := exec.Command("git", "-C", dir, "update-index", "--index-info")
		cmd.Stdin = bytes.NewBufferString("0 0000000000000000000000000000000000000000\tpackage.json\n100644 " + strings.TrimSpace(hash) + " 1\tpackage.json\n100644 " + strings.TrimSpace(hash) + " 2\tpackage.json\n")
		Expect(cmd.Run()).To(Succeed())
		_, err := Begin(context.Background(), dir, []string{"package.json"})
		Expect(err).To(MatchError(ContainSubstring("unmerged")))
		Expect(err.Error()).To(ContainSubstring("git add -- 'package.json'"))
		Expect(err.Error()).To(ContainSubstring("git diff --name-only --diff-filter=U"))
		Expect(err.Error()).To(ContainSubstring("rerun the same repomap deps update command"))
		git("add", "--", "package.json")
		begin("package.json")
	})
})
