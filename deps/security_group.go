package deps

import (
	"fmt"
	"strings"
)

func coalesceSecurityPlans(plans []UpdatePlan) []UpdatePlan {
	var out []UpdatePlan
	indexes := map[[12]string]int{}
	for _, plan := range plans {
		if len(plan.Security) == 0 {
			out = append(out, plan)
			continue
		}
		key := [12]string{string(plan.Manager), plan.File, plan.Name, plan.Scope, plan.OldVersion, plan.NewVersion, plan.Error, plan.StageError, plan.Skipped, plan.PackageName, plan.ResolvedRef, fmt.Sprint(plan.Written, plan.Checked, plan.DryRun)}
		if index, ok := indexes[key]; ok {
			existing := &out[index]
			for _, alert := range plan.Security {
				found := false
				for _, other := range existing.Security {
					if alert.Number == other.Number && alert.URL == other.URL {
						found = true
						break
					}
				}
				if !found {
					existing.Security = append(existing.Security, alert)
				}
			}
			seen := map[string]bool{}
			for _, chain := range existing.ImportChains {
				seen[strings.Join(chain, "\x00")] = true
			}
			for _, chain := range plan.ImportChains {
				k := strings.Join(chain, "\x00")
				if !seen[k] {
					existing.ImportChains = append(existing.ImportChains, chain)
					seen[k] = true
				}
			}
		} else {
			indexes[key] = len(out)
			out = append(out, plan)
		}
	}
	return out
}
