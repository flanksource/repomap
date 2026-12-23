package deps

import (
	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/api"
)

type UpdatePlans []UpdatePlan

func (plans UpdatePlans) FormatView(opts clicky.FormatOptions) (any, error) {
	switch opts.ResolveFormat() {
	case "json", "ndjson", "yaml":
		return []UpdatePlan(plans), nil
	default:
		return api.NewTableFrom([]UpdatePlan(plans)), nil
	}
}

func (e *UpdateError) FormatView(opts clicky.FormatOptions) (any, error) {
	switch opts.ResolveFormat() {
	case "json", "ndjson", "yaml":
		type result struct {
			UpdatePlan
			Status string `json:"status"`
		}
		rows := make([]result, len(e.Plans))
		for i, plan := range e.Plans {
			rows[i] = result{UpdatePlan: plan, Status: e.Rows[i]["status"].String()}
		}
		return rows, nil
	default:
		return e.TextTable, nil
	}
}
