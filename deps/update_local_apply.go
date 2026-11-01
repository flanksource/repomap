package deps

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/mod/modfile"
)

const localLinkSkipReason = "linked to a local checkout; pass --source remote (or press o) to switch to the published release"

func (r updateRequest) switchesSource() bool {
	return r.Source == UpdateSourceLocal || r.Source == UpdateSourceRemote && r.Candidate.local != nil
}

// switchTo describes the source change a request applies, for the plan.
func (r updateRequest) switchTo() string {
	switch {
	case r.Source == UpdateSourceLocal && r.localTarget != nil:
		return "local " + r.localTarget.label()
	case r.switchesSource():
		return string(UpdateSourceRemote)
	default:
		return ""
	}
}

// requestIsNoop reports a request that would rewrite a dependency to exactly
// what it already is.
func requestIsNoop(r updateRequest) bool {
	return !r.switchesSource() && selectedVersionIsCurrent(r.Candidate.Current, r.Version)
}

// filterSourceSwitchCandidates keeps the dependencies that can switch to
// source: linked ones for remote, published ones for local.
func filterSourceSwitchCandidates(candidates []UpdateCandidate, source UpdateSource) []UpdateCandidate {
	var out []UpdateCandidate
	for _, c := range candidates {
		switch {
		case source == UpdateSourceRemote && c.local != nil:
			out = append(out, c)
		case source == UpdateSourceLocal && c.eligibleForLocalSwitch():
			out = append(out, c)
		}
	}
	return out
}

// applyLocalSourceUpdates points every candidate at its checkout under
// opts.LocalRoot. --check reports the checkout each would use.
func applyLocalSourceUpdates(ctx context.Context, candidates []UpdateCandidate, opts UpdateOptions) []UpdatePlan {
	plansByKey := map[string]UpdatePlan{}
	var requests []updateRequest
	for _, c := range candidates {
		target, err := discoverLocalCheckout(ctx, opts.Runner, opts.LocalRoot, c)
		if err != nil {
			plansByKey[c.key()] = failedUpdatePlan(c, err.Error())
			continue
		}
		request := updateRequest{Candidate: c, Source: UpdateSourceLocal, localTarget: target}
		if opts.Check {
			plan := planFromCandidate(c)
			plan.SwitchTo = request.switchTo()
			plan.Checked = true
			plansByKey[c.key()] = plan
			continue
		}
		requests = append(requests, request)
	}
	for key, plan := range applyUpdateRequests(ctx, requests, opts) {
		plansByKey[key] = plan
	}
	return orderedUpdatePlans(candidates, plansByKey)
}

// requestTargetSpec is the name@spec argument the package manager receives.
func requestTargetSpec(r updateRequest) string {
	if r.Source == UpdateSourceLocal {
		return r.Candidate.Name + "@" + r.localTarget.Spec
	}
	return updateTargetSpec(r.Candidate, r.Version)
}

// goSourceCommands edits go.work or go.mod to move a module between its
// checkout and its published release, then pins the release with go get so
// go.sum carries its hashes.
func goSourceCommands(r updateRequest) ([]Command, error) {
	c := r.Candidate
	if r.Source == UpdateSourceLocal {
		target := r.localTarget
		if target.Kind == localSourceGoWorkUse {
			return []Command{{Dir: filepath.Dir(target.File), Name: "go", Args: []string{"work", "edit", "-use=" + target.Spec}}}, nil
		}
		return []Command{{Dir: c.Dir, Name: "go", Args: []string{"mod", "edit", "-replace=" + c.Name + "=" + target.Spec}}}, nil
	}
	version := r.Version
	if version == "" {
		version = c.Current
	}
	var edit Command
	switch c.local.Kind {
	case localSourceGoWorkUse:
		edit = Command{Dir: filepath.Dir(c.local.File), Name: "go", Args: []string{"work", "edit", "-dropuse=" + c.local.Spec}}
	case localSourceGoWorkReplace:
		edit = Command{Dir: filepath.Dir(c.local.File), Name: "go", Args: []string{"work", "edit", "-dropreplace=" + c.Name}}
	case localSourceGoReplace:
		edit = Command{Dir: c.Dir, Name: "go", Args: []string{"mod", "edit", "-dropreplace=" + c.Name}}
	default:
		return nil, fmt.Errorf("%s: unsupported Go local source %q", c.Name, c.local.Kind)
	}
	return []Command{edit, {Dir: c.Dir, Name: "go", Args: []string{"get", c.Name + "@" + version}}}, nil
}

// applyGoSourceSwitch runs one Go module's source switch. Each switch edits a
// shared go.work, so the batches holding them never run concurrently.
func applyGoSourceSwitch(ctx context.Context, r updateRequest, plan *UpdatePlan, opts UpdateOptions) {
	commands, err := goSourceCommands(r)
	if err != nil {
		plan.Error = err.Error()
		return
	}
	plan.SourceCommand = append([]string{commands[0].Name}, commands[0].Args...)
	if len(commands) > 1 {
		last := commands[len(commands)-1]
		plan.Command = append([]string{last.Name}, last.Args...)
	}
	if opts.DryRun {
		plan.DryRun = true
		return
	}
	for _, cmd := range commands {
		result, err := opts.Runner.Run(ctx, cmd)
		if err != nil {
			plan.Error = commandFailure(cmd, result, err)
			return
		}
	}
	plan.Written = true
	if file := goSourceSwitchFile(r); file != "" && filepath.Base(file) == "go.work" {
		plan.ChangedFiles = append(plan.ChangedFiles, cwdRelativePath(file))
	}
}

func goSourceSwitchFile(r updateRequest) string {
	if r.Source == UpdateSourceLocal {
		return r.localTarget.File
	}
	return r.Candidate.local.File
}

// sourceSwitchWritePaths are the files a switch edits beyond the manager's own
// manifest and lockfile; they serialize batches but are never staged, since a
// go.work is usually untracked.
func sourceSwitchWritePaths(r updateRequest) []string {
	if r.Candidate.Manager != ManagerGo || !r.switchesSource() {
		return nil
	}
	return []string{goSourceSwitchFile(r)}
}

// verifySourceSwitches re-reads each switched manifest and fails a plan whose
// dependency still resolves from the old source.
func verifySourceSwitches(requests []updateRequest, plans []UpdatePlan, opts UpdateOptions) {
	if opts.DryRun {
		return
	}
	for i, r := range requests {
		if !plans[i].Written || plans[i].Error != "" || !r.switchesSource() {
			continue
		}
		local, err := currentLocalSource(r.Candidate)
		if err != nil {
			plans[i].Error = err.Error()
			continue
		}
		switch {
		case r.Source == UpdateSourceRemote && local != nil:
			plans[i].Error = fmt.Sprintf("%s still resolves locally from %s", r.Candidate.Name, local.label())
		case r.Source == UpdateSourceLocal && (local == nil || filepath.Clean(local.Path) != filepath.Clean(r.localTarget.Path)):
			plans[i].Error = fmt.Sprintf("%s does not resolve from %s after the switch", r.Candidate.Name, r.localTarget.Path)
		}
	}
}

// currentLocalSource reads the candidate's manifest from disk and reports where
// the dependency resolves locally now, using the same rules as discovery.
func currentLocalSource(c UpdateCandidate) (*localSource, error) {
	if c.Manager == ManagerGo {
		goMod := filepath.Join(c.Dir, "go.mod")
		data, err := os.ReadFile(goMod)
		if err != nil {
			return nil, err
		}
		file, err := modfile.Parse(goMod, data, nil)
		if err != nil {
			return nil, err
		}
		ws, err := findGoWorkspace(c.Dir)
		if err != nil {
			return nil, err
		}
		version := c.Current
		for _, req := range file.Require {
			if req.Mod.Path == c.Name {
				version = req.Mod.Version
			}
		}
		return goLocalSource(goMod, file, ws, c.Name, version), nil
	}
	manifest := filepath.Join(c.Dir, "package.json")
	data, err := os.ReadFile(manifest)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, fmt.Errorf("%s: %w", manifest, err)
	}
	var section map[string]string
	if raw, ok := fields[c.Scope]; ok {
		if err := json.Unmarshal(raw, &section); err != nil {
			return nil, fmt.Errorf("%s %s: %w", manifest, c.Scope, err)
		}
	}
	spec, ok := section[c.Name]
	if !ok {
		return nil, fmt.Errorf("%s: %s is no longer declared in %s", manifest, c.Name, c.Scope)
	}
	if !isLocalPackageSpec(spec) {
		return nil, nil
	}
	return npmLocalSource(manifest, c.Name, spec)
}
