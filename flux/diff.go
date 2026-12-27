package flux

import (
	"context"
	"reflect"
	"slices"
	"strings"

	"github.com/flanksource/repomap/kubernetes"
)

// Change is one object Flux would add, change or delete on a target.
type Change struct {
	Target    string                      `json:"target"`
	Component string                      `json:"component"`
	Object    string                      `json:"object"`
	Type      kubernetes.SourceChangeType `json:"type"`
	Severity  kubernetes.ChangeSeverity   `json:"severity"`
	Fields    []string                    `json:"fields,omitempty"`
}

// Diff renders host at base and head and compares everything it deploys. An
// empty head is the working tree.
func Diff(ctx context.Context, tools *Tools, config Config, repo, base, head string, host Target) ([]Change, []string, error) {
	before, err := Render(ctx, tools, config, repo, base, host)
	if err != nil {
		return nil, nil, err
	}
	after, err := Render(ctx, tools, config, repo, head, host)
	if err != nil {
		return nil, nil, err
	}
	var changes []Change
	var notices []string
	for _, target := range sortedKeys(after) {
		changes = append(changes, compare(target, before[target], after[target])...)
		for side, rendering := range map[string]*Rendering{"base": before[target], "head": after[target]} {
			if rendering == nil {
				continue
			}
			if err := rendering.Failed(); err != nil {
				for _, line := range strings.Split(err.Error(), "\n") {
					notices = append(notices, side+": "+line)
				}
			}
		}
	}
	slices.Sort(notices)
	return changes, notices, nil
}

type located struct {
	component string
	object    Object
}

func objectsByID(rendering *Rendering) map[string]located {
	out := map[string]located{}
	if rendering == nil {
		return out
	}
	for _, component := range rendering.Components {
		for _, object := range component.Objects {
			id := object.ID()
			if object.Namespace() == "" && component.Namespace != "" {
				id = object.Kind() + "/" + component.Namespace + "/" + object.Name()
			}
			out[object.group()+" "+id] = located{component.ID, object}
		}
	}
	return out
}

func compare(target string, before, after *Rendering) []Change {
	old, current := objectsByID(before), objectsByID(after)
	keys := map[string]bool{}
	for key := range old {
		keys[key] = true
	}
	for key := range current {
		keys[key] = true
	}
	var changes []Change
	for _, key := range sortedKeys(keys) {
		was, existed := old[key]
		is, exists := current[key]
		_, id, _ := strings.Cut(key, " ")
		change := Change{Target: target, Object: id}
		switch {
		case !existed:
			change.Component, change.Type, change.Severity = is.component, kubernetes.SourceChangeTypeAdded, kubernetes.ChangeSeverityLow
		case !exists:
			change.Component, change.Type, change.Severity = was.component, kubernetes.SourceChangeTypeDeleted, kubernetes.ChangeSeverityHigh
		default:
			change.Fields = changedFields("", map[string]any(was.object), map[string]any(is.object))
			if len(change.Fields) == 0 {
				continue
			}
			change.Component, change.Type, change.Severity = is.component, kubernetes.SourceChangeTypeModified, kubernetes.ChangeSeverityMedium
		}
		changes = append(changes, change)
	}
	return changes
}

// changedFields lists the paths that differ, without their values, since a
// value can be sensitive.
func changedFields(path string, before, after any) []string {
	old, oldIsMap := before.(map[string]any)
	current, currentIsMap := after.(map[string]any)
	if !oldIsMap || !currentIsMap {
		if reflect.DeepEqual(before, after) {
			return nil
		}
		return []string{path}
	}
	keys := map[string]bool{}
	for key := range old {
		keys[key] = true
	}
	for key := range current {
		keys[key] = true
	}
	var fields []string
	for _, key := range sortedKeys(keys) {
		fields = append(fields, changedFields(strings.TrimPrefix(path+"."+key, "."), old[key], current[key])...)
	}
	return fields
}
