package deps

import "strings"

func coalesceSecurityImages(plans []UpdatePlan) []UpdatePlan {
	var out []UpdatePlan
	indexes := map[[4]string]int{}
	for _, plan := range plans {
		if plan.ImageSecurity == nil || plan.Written || plan.Error != "" || plan.StageError != "" {
			out = append(out, plan)
			continue
		}
		key := [4]string{plan.ImageSecurity.Before.Reference, plan.ImageSecurity.Before.DigestReference, plan.NewVersion, plan.Skipped}
		if len(plan.Consumers) == 0 {
			plan.Consumers = []string{plan.File + " (" + plan.Scope + ")"}
		}
		if i, ok := indexes[key]; ok {
			for _, location := range plan.Consumers {
				if !containsString(out[i].Consumers, location) {
					out[i].Consumers = append(out[i].Consumers, location)
				}
			}
			out[i].Scope = strings.Join(out[i].Consumers, "; ")
		} else {
			indexes[key] = len(out)
			out = append(out, plan)
		}
	}
	return out
}
