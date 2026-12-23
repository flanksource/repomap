package deps

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/flanksource/clicky/task"
	"github.com/flanksource/repomap/deps/security"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type taskLaneRunner struct{ started, release chan struct{} }

func (r taskLaneRunner) Run(ctx context.Context, cmd Command) (CommandResult, error) {
	if filepath.Base(cmd.Dir) == "bad" {
		return CommandResult{}, errors.New("failed lane")
	}
	close(r.started)
	select {
	case <-r.release:
		return CommandResult{}, nil
	case <-ctx.Done():
		return CommandResult{}, ctx.Err()
	}
}

var _ = Describe("update task completion", func() {
	It("completes a security preview with only one global slot", func() {
		task.SetMaxConcurrent(1)
		defer task.SetMaxConcurrent(4)
		dir := GinkgoT().TempDir()
		writeNodeFixture(dir, "package.json", `{"dependencies":{"example-lib":"1.0.0"}}`)
		writeNodeFixture(dir, "package-lock.json", `{"packages":{"":{"dependencies":{"example-lib":"1.0.0"}},"node_modules/example-lib":{"version":"1.0.0"}}}`)
		alert := securityAlert("package-lock.json", "npm", "example-lib")
		runner := &updateFakeRunner{responses: map[string]CommandResult{"npm view example-lib versions --json": {Stdout: `["1.0.0","2.0.0"]`}}}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		plans, err := Update(ctx, dir, UpdateOptions{Security: true, Check: true, Repository: "acme/app", Managers: []Manager{ManagerNPM}, Runner: securityRunner{root: dir, fake: runner}, AlertSource: alertSourceFunc(func(context.Context, string) ([]security.Alert, error) { return []security.Alert{alert}, nil })})
		Expect(err).NotTo(HaveOccurred())
		Expect(plans).To(ConsistOf(And(HaveField("Checked", true), HaveField("NewVersion", "2.0.0"))))
	})
	It("drains independent lanes after a failure before returning plans", func() {
		root := GinkgoT().TempDir()
		requests := []updateRequest{}
		for _, name := range []string{"bad", "good"} {
			requests = append(requests, updateRequest{Candidate: UpdateCandidate{Manager: ManagerNPM, Name: "example-lib", Dir: filepath.Join(root, name), Scope: "dependencies", Current: "1.0.0"}, Version: "2.0.0"})
		}
		plans := make([]UpdatePlan, len(requests))
		runner := taskLaneRunner{make(chan struct{}), make(chan struct{})}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			runUpdateLanes(ctx, groupUpdateBatchesIntoLanes(groupUpdateRequestsIntoBatches(requests)), requests, plans, UpdateOptions{Runner: runner})
		}()
		Eventually(runner.started).Should(BeClosed())
		Consistently(done, 100*time.Millisecond).ShouldNot(BeClosed())
		close(runner.release)
		Eventually(done).Should(BeClosed())
		Expect(plans[0].Error).To(ContainSubstring("failed lane"))
		Expect(plans[1].Written).To(BeTrue())
	})
})
