package deps

import (
	"errors"
	"fmt"
	"strings"

	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/api"
)

type UpdateError struct {
	api.TextTable
	Plans []UpdatePlan `json:"plans"`
	cause error
}

func (e *UpdateError) Error() string { return e.cause.Error() }
func (e *UpdateError) Unwrap() error { return e.cause }

func finishUpdate(plans []UpdatePlan) ([]UpdatePlan, error) {
	var failures []error
	ids := map[string]int{}
	table := api.NewTableFrom(plans)
	for i, plan := range plans {
		var status []string
		for _, failure := range []struct{ label, reason string }{
			{"failed", plan.Error}, {"stage failed", plan.StageError},
		} {
			if failure.reason == "" {
				continue
			}
			key := failure.label + ": " + failure.reason
			id, found := ids[key]
			if !found {
				id = len(failures) + 1
				ids[key] = id
				failures = append(failures, fmt.Errorf("[%d] %s (%s): %s", id, plan.Name, plan.File, key))
			}
			status = append(status, fmt.Sprintf("%s [%d]", failure.label, id))
		}
		if len(status) > 0 {
			table.Rows[i]["status"] = api.NewTypedValue(clicky.Text(strings.Join(status, "; "), "text-red-600"))
		}
	}
	if len(failures) == 0 {
		return plans, nil
	}
	return plans, &UpdateError{TextTable: table, Plans: plans, cause: errors.Join(failures...)}
}

func commandFailure(cmd Command, result CommandResult, err error) string {
	return fmt.Sprintf("%s (cwd %s): %v: %s", cmd.String(), cmd.Dir, err, strings.TrimSpace(result.Stderr+"\n"+result.Stdout))
}
