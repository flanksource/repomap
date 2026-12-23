package deps

import (
	"context"
	"time"

	"github.com/flanksource/clicky/task"
	"github.com/flanksource/repomap/imageupdate"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type deadlineImageResolver struct {
	fakeImageVersionResolver
	budgets chan time.Duration
}

func (r deadlineImageResolver) ResolveLatestVersions(ctx context.Context, target imageupdate.UpdateTarget) (imageupdate.LatestVersions, error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		r.budgets <- 0
	} else {
		r.budgets <- time.Until(deadline)
	}
	if updateTargetName(target) == "example/slow" {
		if ok {
			<-ctx.Done()
		}
		return imageupdate.LatestVersions{}, context.DeadlineExceeded
	}
	return r.fakeImageVersionResolver.ResolveLatestVersions(ctx, target)
}

var _ = Describe("image lookup timeout", func() {
	It("bounds each image lookup to 30 seconds and preserves successful updates after a timeout", func() {
		dir := GinkgoT().TempDir()
		writeNodeFixture(dir, "Dockerfile", "FROM example/slow:1.0.0 AS slow\nFROM example/good:1.0.0\n")
		writeNodeFixture(dir, "package.json", `{"dependencies":{"example-lib":"1.0.0"}}`)
		Expect(prepareUpdateTestRepo(dir)).To(Succeed())
		resolver := deadlineImageResolver{
			fakeImageVersionResolver: fakeImageVersionResolver{"example/good": {"1.0.0", "2.0.0"}},
			budgets:                  make(chan time.Duration, 2),
		}
		runner := &updateFakeRunner{responses: map[string]CommandResult{"npm view example-lib versions --json": {Stdout: `["1.0.0","2.0.0"]`}}}
		plans, err := Update(context.Background(), dir, UpdateOptions{
			Managers: []Manager{ManagerImage, ManagerNPM}, Check: true, ImageResolver: resolver, Runner: runner,
		})
		Expect(err).To(BeAssignableToTypeOf(&UpdateError{}))
		Expect(plans).To(ConsistOf(
			And(HaveField("Name", "example/slow"), HaveField("Error", ContainSubstring("context deadline exceeded"))),
			And(HaveField("Name", "example/good"), HaveField("NewVersion", "2.0.0"), HaveField("Checked", true)),
			And(HaveField("Name", "example-lib"), HaveField("NewVersion", "2.0.0"), HaveField("Checked", true)),
		))
		Expect(task.SnapshotAll("Resolving dependency versions")).To(ContainElement(And(
			HaveField("Name", "image example/slow"),
			HaveField("Logs", ContainElement(And(
				HaveField("Level", "warn"),
				HaveField("Message", ContainSubstring("context deadline exceeded")),
			))),
		)))
		for range 2 {
			Expect(<-resolver.budgets).To(BeNumerically("~", 30*time.Second, time.Second))
		}
	})
})
