package deps

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/flanksource/repomap/deps/internal/gitstage"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const conflictModBase = "module example.com/app\n\ngo 1.22\n\nrequire example.com/lib v1.0.0\n"
const conflictModOther = "module example.com/app\n\ngo 1.22\n\nrequire example.com/lib v1.1.0\n"

var _ = Describe("Go conflict recovery", func() {
	var dir string
	git := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))
		return string(out)
	}
	write := func(name, data string) {
		Expect(os.WriteFile(filepath.Join(dir, name), []byte(data), 0600)).To(Succeed())
	}
	unmerge := func() {
		base := strings.TrimSpace(git("hash-object", "go.mod"))
		write("go.mod", conflictModOther)
		other := strings.TrimSpace(git("hash-object", "-w", "go.mod"))
		cmd := exec.Command("git", "-C", dir, "update-index", "--index-info")
		cmd.Stdin = bytes.NewBufferString(fmt.Sprintf("0 %s\tgo.mod\n100644 %s 1\tgo.mod\n100644 %s 2\tgo.mod\n100644 %s 3\tgo.mod\n", strings.Repeat("0", 40), base, base, other))
		Expect(cmd.Run()).To(Succeed())
		write("go.mod", "<<<<<<< current\n"+conflictModBase+"=======\n"+conflictModOther+">>>>>>> incoming\n")
	}
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		git("init", "--quiet")
		write("go.mod", conflictModBase)
		write("other.txt", "keep staged\n")
		git("add", "--", "go.mod", "other.txt")
		unmerge()
	})
	DescribeTable("applies the selected Git side only after preview", func(action ConflictAction, want string) {
		calls := 0
		opts := UpdateOptions{ResolveConflict: func(_ context.Context, p ConflictPrompt) (ConflictAction, error) {
			calls++
			if calls == 1 {
				Expect(p.Actions).To(ContainElement(action))
				return action, nil
			}
			Expect(p.Preview).To(ContainSubstring("Proposed working-file changes"))
			Expect(git("ls-files", "--unmerged")).NotTo(BeEmpty())
			return ConflictApply, nil
		}}
		Expect(recoverGoModule(context.Background(), dir, opts)).To(Succeed())
		Expect(calls).To(Equal(2))
		Expect(git("ls-files", "--unmerged")).To(BeEmpty())
		Expect(git("show", ":go.mod")).To(Equal(want))
		Expect(git("show", ":other.txt")).To(Equal("keep staged\n"))
		Expect(os.ReadFile(filepath.Join(dir, "go.mod"))).To(Equal([]byte(want)))
	}, Entry("stage 2", ConflictStage2, conflictModBase), Entry("stage 3", ConflictStage3, conflictModOther))
	It("never calls the resolver with yes, check or dry-run", func() {
		for _, opts := range []UpdateOptions{{NoConflictPrompt: true}, {Check: true}, {DryRun: true}} {
			opts.ResolveConflict = func(context.Context, ConflictPrompt) (ConflictAction, error) {
				Fail("unexpected prompt")
				return "", nil
			}
			action, err := chooseConflict(context.Background(), opts, ConflictPrompt{})
			Expect(err).NotTo(HaveOccurred())
			Expect(action).To(Equal(ConflictSkip))
		}
	})
	It("preserves files and the index when a preview is rejected", func() {
		before := git("ls-files", "--stage")
		calls := 0
		err := recoverGoModule(context.Background(), dir, UpdateOptions{ResolveConflict: func(context.Context, ConflictPrompt) (ConflictAction, error) {
			calls++
			switch calls {
			case 1:
				return ConflictStage2, nil
			case 2:
				return ConflictBack, nil
			default:
				return ConflictSkip, nil
			}
		}})
		Expect(err).To(MatchError(ContainSubstring("unresolved Go conflict")))
		Expect(git("ls-files", "--stage")).To(Equal(before))
	})
	It("detects an index conflict even after markers are removed", func() {
		write("go.mod", conflictModOther)
		calls := 0
		Expect(recoverGoModule(context.Background(), dir, UpdateOptions{ResolveConflict: func(_ context.Context, p ConflictPrompt) (ConflictAction, error) {
			calls++
			if calls == 1 {
				Expect(p.Actions).To(ContainElement(ConflictWorking))
				return ConflictWorking, nil
			}
			return ConflictApply, nil
		}})).To(Succeed())
		Expect(git("ls-files", "--unmerged")).To(BeEmpty())
	})
	It("rejects a working-file change during confirmation", func() {
		calls := 0
		err := recoverGoModule(context.Background(), dir, UpdateOptions{ResolveConflict: func(context.Context, ConflictPrompt) (ConflictAction, error) {
			calls++
			if calls == 1 {
				return ConflictStage2, nil
			}
			write("go.mod", conflictModOther)
			return ConflictApply, nil
		}})
		Expect(err).To(MatchError(ContainSubstring("changed during review")))
		Expect(git("ls-files", "--unmerged")).NotTo(BeEmpty())
	})
	It("regenerates using a scratch modfile and leaves the working pair untouched", func() {
		write("go.mod", conflictModBase)
		review, err := gitstage.Inspect(context.Background(), dir, []string{"go.mod", "go.sum"})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(review.Close)
		runner := &updateFakeRunner{responses: map[string]CommandResult{}, beforeRun: func(cmd Command) {
			Expect(cmd.Dir).To(Equal(dir))
			Expect(cmd.Env).To(Equal([]string{"GOWORK=off"}))
			Expect(cmd.Args[:2]).To(Equal([]string{"mod", "tidy"}))
			path := strings.TrimPrefix(cmd.Args[2], "-modfile=")
			Expect(path).NotTo(Equal(filepath.Join(dir, "go.mod")))
			Expect(os.WriteFile(strings.TrimSuffix(path, ".mod")+".sum", []byte(""), 0600)).To(Succeed())
		}, succeedByDefault: true}
		files, err := regenerateGoChecksums(context.Background(), review, UpdateOptions{Runner: runner})
		Expect(err).NotTo(HaveOccurred())
		Expect(files["go.mod"]).To(Equal([]byte(conflictModBase)))
		Expect(git("ls-files", "--unmerged")).NotTo(BeEmpty())
	})
	DescribeTable("recovers a staging overlap without rerunning go get", func(action ConflictAction, staged bool) {
		write("go.mod", conflictModBase)
		git("add", "--", "go.mod")
		write("go.mod", conflictModOther)
		updated := strings.ReplaceAll(conflictModOther, "v1.1.0", "v1.2.0")
		runner := &updateFakeRunner{succeedByDefault: true, beforeRun: func(cmd Command) {
			Expect(cmd.Name).To(Equal("go"))
			Expect(cmd.Args[0]).To(Equal("get"))
			write("go.mod", updated)
		}}
		calls := 0
		plans, err := Update(context.Background(), dir, UpdateOptions{Managers: []Manager{ManagerGo}, Version: "v1.2.0", Runner: runner, ResolveConflict: func(_ context.Context, p ConflictPrompt) (ConflictAction, error) {
			calls++
			Expect(p.Phase).To(Equal("Staging"))
			if calls == 1 {
				return action, nil
			}
			Expect(p.Preview).To(ContainSubstring("v1.2.0"))
			return ConflictApply, nil
		}})
		Expect(runner.commands).To(HaveLen(1))
		Expect(plans).To(HaveLen(1))
		Expect(os.ReadFile(filepath.Join(dir, "go.mod"))).To(Equal([]byte(updated)))
		if staged {
			Expect(err).NotTo(HaveOccurred())
			Expect(plans[0].Staged).To(ContainElement(cwdRelativePath(filepath.Join(dir, "go.mod"))))
			Expect(git("show", ":go.mod")).To(Equal(updated))
		} else {
			Expect(err).To(HaveOccurred())
			Expect(plans[0].StageError).NotTo(BeEmpty())
			Expect(git("show", ":go.mod")).To(Equal(conflictModBase))
		}
	}, Entry("full file acceptance", ConflictStage, true), Entry("leave unstaged", ConflictSkip, false))
	It("keeps a skipped Go conflict visible while an independent npm update completes", func() {
		write("package.json", `{"name":"app","dependencies":{"example-lib":"1.0.0"}}`)
		git("add", "--", "package.json")
		runner := &updateFakeRunner{succeedByDefault: true, beforeRun: func(cmd Command) {
			Expect(cmd.Name).To(Equal("npm"))
			write("package.json", `{"name":"app","dependencies":{"example-lib":"2.0.0"}}`)
		}}
		plans, err := Update(context.Background(), dir, UpdateOptions{Managers: []Manager{ManagerGo, ManagerNPM}, Version: "2.0.0", Runner: runner, ResolveConflict: func(context.Context, ConflictPrompt) (ConflictAction, error) { return ConflictSkip, nil }})
		Expect(err).To(HaveOccurred())
		Expect(plans).To(ContainElement(And(HaveField("Manager", ManagerNPM), HaveField("Written", true), HaveField("Error", ""))))
		Expect(git("show", ":package.json")).To(ContainSubstring("2.0.0"))
		Expect(git("ls-files", "--unmerged")).NotTo(BeEmpty())
	})
})
