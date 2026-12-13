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
	plans = coalesceSecurityPlans(plans)
	plans = coalesceSecurityImages(plans)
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
				failures = append(failures, fmt.Errorf("[%d] %s", id, updateFailureMessage(plans, failure.label, failure.reason)))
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

func updateFailureMessage(plans []UpdatePlan, label, reason string) string {
	var files []string
	dependencies, alerts := map[string]bool{}, map[string]bool{}
	for _, plan := range plans {
		failure := plan.Error
		if label == "stage failed" {
			failure = plan.StageError
		}
		if failure != reason {
			continue
		}
		if !containsString(files, plan.File) {
			files = append(files, plan.File)
		}
		dependencies[plan.File+"\x00"+plan.Name] = true
		for _, alert := range plan.Security {
			alerts[fmt.Sprint(alert.Number)+"\x00"+alert.URL] = true
		}
	}
	counts := fmt.Sprintf("%d %s", len(dependencies), pluralizeDependency(len(dependencies)))
	if len(alerts) == 1 {
		counts += ", 1 alert"
	} else if len(alerts) > 1 {
		counts += fmt.Sprintf(", %d alerts", len(alerts))
	}
	target := fmt.Sprintf("%s (%s)", strings.Join(files, ", "), counts)
	if label != "stage failed" {
		return fmt.Sprintf("%s: %s: %s", target, label, reason)
	}
	lines := strings.Split(reason, "\n")
	for i, line := range lines {
		if line != "" {
			lines[i] = "    " + line
		}
	}
	return fmt.Sprintf("Could not stage %s\n%s", target, strings.Join(lines, "\n"))
}
