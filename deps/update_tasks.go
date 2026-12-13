package deps

import (
	"context"

	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/task"
	fc "github.com/flanksource/commons/context"
)

func updateTask[T any](ctx context.Context, name string, run func(fc.Context, *task.Task) (T, error), opts ...task.Option) task.TypedTask[T] {
	return clicky.StartTask(name, run, append([]task.Option{task.WithContext(ctx), task.WithCancellationDrain(), task.WithRetryConfig(task.RetryConfig{MaxRetries: 0})}, opts...)...)
}

type securityDiscoveryResult struct {
	Candidates []UpdateCandidate
	Reports    []UpdatePlan
}

type securityCheckoutResult struct {
	Checkouts []securityCheckout
	Reports   []UpdatePlan
}

func imageSecurityTask(ctx context.Context, candidates []UpdateCandidate, opts UpdateOptions) task.TypedTask[securityDiscoveryResult] {
	return updateTask(ctx, "Scanning image security", func(ctx fc.Context, _ *task.Task) (securityDiscoveryResult, error) {
		selected, reports, err := discoverImageSecurityUpdates(ctx, candidates, opts)
		return securityDiscoveryResult{selected, reports}, err
	}, task.WithSlots(0))
}

func updatePhase(ctx context.Context, name string, plans []UpdatePlan, run func(context.Context)) {
	before := make([][2]string, len(plans))
	for i, plan := range plans {
		before[i] = [2]string{plan.Error, plan.StageError}
	}
	_, err := updateTask(ctx, name, func(ctx fc.Context, _ *task.Task) (struct{}, error) {
		run(ctx)
		var changed []UpdatePlan
		for i, plan := range plans {
			if before[i] != [2]string{plan.Error, plan.StageError} {
				changed = append(changed, plan)
			}
		}
		_, err := finishUpdate(changed)
		return struct{}{}, err
	}).GetResult()
	if err != nil {
		if _, ok := err.(*UpdateError); ok {
			return
		}
		for i := range plans {
			if plans[i].Error == "" {
				plans[i].Error = err.Error()
			}
		}
	}
}
