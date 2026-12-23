package deps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/flanksource/commons/collections"
	"github.com/flanksource/repomap"
	"github.com/flanksource/repomap/deps/internal/actions"
	"github.com/flanksource/repomap/deps/internal/nodespec"
	"github.com/flanksource/repomap/deps/internal/npm"
	"github.com/flanksource/repomap/deps/internal/pnpm"
	"github.com/flanksource/repomap/deps/security"
	"github.com/flanksource/repomap/imageupdate"
	"golang.org/x/mod/modfile"
)

const updateResolveConcurrency = 8

// updateApplyConcurrency is lower than the resolve concurrency: `go get` and
// `npm install` are far heavier than a version lookup and contend on the shared
// module and package caches.
const updateApplyConcurrency = 4

var supportedUpdateManagers = map[Manager]bool{
	ManagerGo:      true,
	ManagerNPM:     true,
	ManagerPNPM:    true,
	ManagerActions: true,
	ManagerImage:   true,
	ManagerHelm:    true,
}

// CandidateSelector picks which dependencies to update and, for each, the
// version to move it to. Both decisions come from one screen so a slow update
// never sits between two questions.
type CandidateSelector func([]UpdateChoice) ([]UpdateSelection, bool)

// VersionSelector answers a single version question.
type VersionSelector func(UpdateVersionPrompt) (string, bool)

type ImageVersionResolver interface {
	Available(context.Context, imageupdate.UpdateTarget) ([]string, error)
	ResolveLatestVersions(context.Context, imageupdate.UpdateTarget) (imageupdate.LatestVersions, error)
	NewImageValue(context.Context, imageupdate.UpdateTarget, string) (string, error)
}

// newDefaultImageResolver builds the resolver a run shares across every image
// and Helm candidate. It is a var so tests can count how many a run constructs.
var newDefaultImageResolver = func() ImageVersionResolver { return imageupdate.NewResolver() }

type UpdateOptions struct {
	NoConflictPrompt   bool
	ResolveConflict    ConflictResolver
	conflictsPrepared  bool
	blockedGo          map[string]error
	ImageScanner       security.ImageScanner
	Recursive          bool
	Security           bool
	Repository         string
	AlertSource        security.Source
	securityCandidates []UpdateCandidate
	Managers           []Manager
	Filters            []string

	// Resource filters for image/helm targets (ignored by package managers).
	Kind      []string
	Namespace []string
	Name      []string
	Selector  []string
	Image     []string
	Chart     []string

	// Latest resolves each matched dependency to its highest stable version;
	// Version applies an explicit version to all matched dependencies. They are
	// mutually exclusive and both bypass the interactive pickers.
	Latest      bool
	Version     string
	Interactive bool

	// GitRef pins every matched Go, npm, or pnpm dependency to the commit a
	// pull/merge request number, branch, tag, or full SHA resolves to on the
	// dependency's own repository.
	GitRef string

	// Source switches every matched dependency to its published release
	// (remote) or to a checkout under LocalRoot (local), and limits the run to
	// dependencies that can make that switch.
	Source    UpdateSource
	LocalRoot string

	Check            bool
	DryRun           bool
	Runner           CommandRunner
	ImageResolver    ImageVersionResolver
	SelectCandidates CandidateSelector
	actionResolver   *actionVersionResolver
}

// DiscoverFilter narrows image/helm targets during discovery by Kubernetes
// resource metadata and image/chart name patterns. It has no effect on package
// managers, whose candidates come from manifest/lockfile parsing.
type DiscoverFilter struct {
	blockedGo       map[string]error
	Recursive       bool
	IncludeIndirect bool
	Matcher         repomap.ResourceMatcher
	ImagePatterns   []string
	ChartPatterns   []string
}

type UpdateCandidate struct {
	conflictFailure bool
	discoveryError  string
	PackageName     string                    `json:"package_name,omitempty"`
	ImageSecurity   *security.ImageChange     `json:"image_security,omitempty"`
	Indirect        bool                      `json:"indirect,omitempty"`
	ImportChains    [][]string                `json:"import_chains,omitempty"`
	Security        []security.Alert          `json:"security,omitempty"`
	Manager         Manager                   `json:"manager"`
	Name            string                    `json:"name"`
	Current         string                    `json:"current"`
	Scope           string                    `json:"scope,omitempty"`
	File            string                    `json:"file"`
	Dir             string                    `json:"dir"`
	Target          *imageupdate.UpdateTarget `json:"-"`
	action          *actions.Reference
	actionSkip      string
	workspace       *pnpm.Workspace
	npmWorkspace    *npm.Workspace
	alias           *nodespec.Spec
	catalog         *pnpm.Reference
	git             *nodeGitSpec
	local           *localSource
	override        *envOverride
	consumers       []string
}

type UpdateChoice struct {
	Candidate        UpdateCandidate `json:"candidate"`
	Versions         []string        `json:"versions"`
	LatestStable     string          `json:"latest_stable,omitempty"`
	LatestPrerelease string          `json:"latest_prerelease,omitempty"`
	UpToDate         bool            `json:"up_to_date,omitempty"`
	ResolvedRef      string          `json:"resolved_ref,omitempty"`
}

// UpdateSelection is a dependency chosen for update together with the version
// it should move to. An empty Version means the dependency was selected but has
// no stable version to move to, unless Source switches it to a local checkout.
type UpdateSelection struct {
	UpdateChoice
	Version string       `json:"version"`
	Source  UpdateSource `json:"source,omitempty"`
	// localTarget is the checkout a Source=local selection points at.
	localTarget *localSource
}

// UpdateVersionPrompt is a single version question standing in for every
// selected occurrence of the same dependency. Candidate is the first
// occurrence; Files lists each distinct manifest the answer will be written to.
type UpdateVersionPrompt struct {
	UpdateChoice
	Files []string `json:"files"`
}

type UpdatePlan struct {
	PackageName   string                `json:"package_name,omitempty"`
	ImageSecurity *security.ImageChange `json:"image_security,omitempty"`
	ImportChains  [][]string            `json:"import_chains,omitempty"`
	Security      []security.Alert      `json:"security,omitempty"`
	Manager       Manager               `json:"manager"`
	Name          string                `json:"name"`
	File          string                `json:"file"`
	Scope         string                `json:"scope,omitempty"`
	OldVersion    string                `json:"old_version"`
	NewVersion    string                `json:"new_version,omitempty"`
	ResolvedRef   string                `json:"resolved_ref,omitempty"`
	Command       []string              `json:"command,omitempty"`
	Written       bool                  `json:"written"`
	DryRun        bool                  `json:"dry_run"`
	Checked       bool                  `json:"checked,omitempty"`
	Skipped       string                `json:"skipped,omitempty"`
	Staged        []string              `json:"staged,omitempty"`
	StageError    string                `json:"stage_error,omitempty"`
	Error         string                `json:"error,omitempty"`
	ChangedFiles  []string              `json:"changed_files,omitempty"`
	SourceFile    string                `json:"source_file,omitempty"`
	Consumers     []string              `json:"consumers,omitempty"`
	// Local is where the dependency currently resolves locally, if anywhere.
	Local string `json:"local,omitempty"`
	// SwitchTo is the source change applied: "remote" or "local <path>".
	SwitchTo      string   `json:"switch_to,omitempty"`
	SourceCommand []string `json:"source_command,omitempty"`
}

func Update(ctx context.Context, path string, opts UpdateOptions) ([]UpdatePlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if path == "" {
		path = "."
	}
	if opts.Latest && opts.Version != "" {
		return nil, fmt.Errorf("--latest and --version are mutually exclusive")
	}
	if opts.Interactive && (opts.Latest || opts.Check || opts.Version != "" || opts.Source != UpdateSourceKeep) {
		return nil, fmt.Errorf("--interactive cannot be combined with --latest, --stable, -y, --check, --version, or --source")
	}
	if _, err := ParseUpdateSource(string(opts.Source)); err != nil {
		return nil, err
	}
	if opts.Source == UpdateSourceLocal && (opts.Version != "" || opts.Latest) {
		return nil, fmt.Errorf("--source local points dependencies at checkouts and takes no --version, --latest, --stable, or -y")
	}
	if opts.Source != UpdateSourceKeep && opts.Security {
		return nil, fmt.Errorf("--source cannot be combined with --security")
	}
	if opts.Repository != "" && !opts.Security {
		return nil, fmt.Errorf("--repo requires --security")
	}
	if opts.GitRef != "" && (opts.Latest || opts.Version != "" || opts.Interactive || opts.Check || opts.Source != UpdateSourceKeep || opts.Security) {
		return nil, fmt.Errorf("a #<ref> pin cannot be combined with --latest, --stable, --version, --interactive, --check, --source, or --security")
	}
	var recoveryErr error
	opts, recoveryErr = prepareGoConflicts(ctx, path, opts)
	if recoveryErr != nil {
		return nil, recoveryErr
	}
	if opts.Security {
		return updateSecurity(ctx, path, opts)
	}
	if opts.Repository != "" {
		return nil, fmt.Errorf("--repo requires --security")
	}
	managers, err := updateManagers(opts.Managers)
	if err != nil {
		return nil, err
	}
	patterns := splitUpdatePatterns(opts.Filters)
	if opts.Runner == nil {
		opts.Runner = ExecRunner{}
	}
	opts.actionResolver = newActionVersionResolver(opts.Runner)
	// One resolver per run keeps its version memo and singleflight alive across
	// every candidate, and builds the registry keychain (which shells out to
	// Docker credential helpers) once instead of per candidate.
	if opts.ImageResolver == nil && len(imageUpdateManagers(managers)) > 0 {
		opts.ImageResolver = newDefaultImageResolver()
	}

	filter := DiscoverFilter{
		blockedGo:     opts.blockedGo,
		Recursive:     opts.Recursive,
		Matcher:       repomap.NewResourceMatcher(opts.Kind, opts.Namespace, opts.Name, opts.Selector),
		ImagePatterns: splitUpdatePatterns(opts.Image),
		ChartPatterns: splitUpdatePatterns(opts.Chart),
	}
	candidates := opts.securityCandidates
	if candidates == nil {
		candidates, err = DiscoverUpdateCandidates(path, managers, filter)
	}
	if err != nil {
		var partial *UpdateError
		if !errors.As(err, &partial) {
			return nil, err
		}
	}
	candidates = filterUpdateCandidates(candidates, patterns)
	if len(candidates) == 0 {
		if len(patterns) > 0 {
			return nil, fmt.Errorf("no direct dependencies matched %q", strings.Join(patterns, ","))
		}
		return nil, fmt.Errorf("no updatable dependencies found")
	}
	if opts.GitRef != "" {
		plans, err := applyGitRefUpdates(ctx, candidates, opts)
		if err != nil {
			return nil, err
		}
		return finishUpdate(plans)
	}
	if opts.Source != UpdateSourceKeep {
		if candidates = filterSourceSwitchCandidates(candidates, opts.Source); len(candidates) == 0 {
			return nil, fmt.Errorf("no matched dependencies can switch to --source %s", opts.Source)
		}
	}
	if opts.Source == UpdateSourceLocal {
		return finishUpdate(applyLocalSourceUpdates(ctx, candidates, opts))
	}

	// --check lists available updates without writing; it takes precedence over
	// the write modes so `--check --version`/`--check --latest` never mutate files.
	if opts.Check {
		choices, plansByKey := resolveUpdateChoices(ctx, candidates, opts)
		for _, choice := range choices {
			plan := checkUpdatePlan(choice)
			if opts.Source == UpdateSourceRemote {
				plan.SwitchTo = string(UpdateSourceRemote)
				if choice.Candidate.Manager == ManagerGo {
					plan.NewVersion = choice.Candidate.Current
				}
			}
			plansByKey[choice.Candidate.key()] = plan
		}
		return finishUpdate(orderedUpdatePlans(candidates, plansByKey))
	}

	// --version applies an explicit version to every matched dependency without
	// listing available versions (it only validates image/helm availability).
	if opts.Version != "" {
		return finishUpdate(applyExplicitVersionUpdates(ctx, candidates, opts))
	}

	choices, plansByKey := resolveUpdateChoices(ctx, candidates, opts)

	// --latest resolves each candidate to its highest stable version; a bare
	// --source remote keeps each Go require pin and takes the latest release of
	// each linked package.
	if opts.Latest || opts.Source == UpdateSourceRemote {
		applyLatestUpdates(ctx, candidates, choices, plansByKey, opts)
		return finishUpdate(orderedUpdatePlans(candidates, plansByKey))
	}

	if len(choices) == 0 {
		return finishUpdate(orderedUpdatePlans(candidates, plansByKey))
	}

	var selected []UpdateSelection
	var ok bool
	if opts.SelectCandidates == nil {
		selected, ok, err = runUpdateChoiceTreePicker(ctx, opts, choices)
		if err != nil {
			return nil, err
		}
	} else {
		selected, ok = opts.SelectCandidates(choices)
	}
	if !ok {
		for _, choice := range choices {
			plansByKey[choice.Candidate.key()] = skippedUpdatePlan(choice.Candidate, "selection cancelled")
		}
		return finishUpdate(orderedUpdatePlans(candidates, plansByKey))
	}
	selectedKeys := map[string]bool{}
	for _, selection := range selected {
		selectedKeys[selection.Candidate.key()] = true
	}
	for _, choice := range choices {
		if !selectedKeys[choice.Candidate.key()] {
			plansByKey[choice.Candidate.key()] = skippedUpdatePlan(choice.Candidate, "not selected")
		}
	}

	// Selection carries its own version, so every question has already been
	// answered by the time anything is applied.
	requests := make([]updateRequest, 0, len(selected))
	for _, selection := range selected {
		version := strings.TrimSpace(selection.Version)
		if selection.Source == UpdateSourceLocal {
			if selection.localTarget == nil {
				return nil, fmt.Errorf("%s: a switch to a local checkout needs its checkout", selection.Candidate.Name)
			}
			requests = append(requests, updateRequest{Candidate: selection.Candidate, Source: UpdateSourceLocal, localTarget: selection.localTarget})
			continue
		}
		if version == "" {
			plansByKey[selection.Candidate.key()] = skippedUpdatePlan(selection.Candidate, noVersionSelectedReason(selection))
			continue
		}
		if selection.Candidate.git != nil {
			picked, isGit, err := parseNodeGitSpec(version)
			if err != nil {
				return nil, err
			}
			if !isGit || picked.Base != selection.Candidate.git.Base || !validCommitSHA(picked.Ref) {
				return nil, fmt.Errorf("%s: Git selection must pin the original source to a full commit SHA", selection.Candidate.Name)
			}
		}
		if selection.Candidate.localNeedsSourceSwitch() && selection.Source != UpdateSourceRemote {
			return nil, fmt.Errorf("%s: a linked package can only be updated by switching it to its published release", selection.Candidate.Name)
		}
		requests = append(requests, updateRequest{Candidate: selection.Candidate, Version: version, Source: selection.Source})
	}
	for key, plan := range applyUpdateRequests(ctx, includeCatalogConsumers(candidates, requests), opts) {
		plansByKey[key] = plan
	}
	return finishUpdate(orderedUpdatePlans(candidates, plansByKey))
}

// noVersionSelectedReason distinguishes a dependency the user left unanswered
// from one that has no stable version to offer in the first place.
func noVersionSelectedReason(selection UpdateSelection) string {
	if selection.Candidate.git != nil {
		return "no commit selected"
	}
	if selection.Candidate.localNeedsSourceSwitch() {
		return localLinkSkipReason
	}
	if selection.UpToDate {
		return "already up to date"
	}
	if selection.LatestStable == "" {
		return "no stable version available"
	}
	return "no version selected"
}

func DiscoverUpdateCandidates(path string, managers []Manager, filter DiscoverFilter) ([]UpdateCandidate, error) {
	defaultManagers := len(managers) == 0
	managers, err := updateManagers(managers)
	if err != nil {
		return nil, err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	var out []UpdateCandidate
	var reports []UpdatePlan
	record := func(project Project, err error) {
		c := UpdateCandidate{Manager: project.Manager, File: project.File, Dir: project.Dir, Name: filepath.Base(project.File), Scope: "discovery", discoveryError: err.Error()}
		c.conflictFailure = filter.blockedGo[project.Dir] != nil
		out = append(out, c)
	}
	var packageErr error
	if packageManagers := packageUpdateManagers(managers); len(packageManagers) > 0 {
		projects, err := discoverUpdateProjects(absPath, packageManagers, filter.Recursive)
		if err != nil {
			packageErr = err
			if !errors.Is(err, ErrNoDependencies) {
				manager := packageManagers[0]
				if len(projects) > 0 && filter.Recursive {
					manager = ManagerGo
				}
				record(Project{Manager: manager, File: absPath, Dir: absPath}, err)
			}
		}
		{
			for _, project := range projects {
				switch project.Manager {
				case ManagerGo:
					if blocked := filter.blockedGo[project.Dir]; blocked != nil {
						record(project, blocked)
						continue
					}
					candidates, err := discoverGoUpdateCandidates(project, filter.IncludeIndirect)
					if err != nil {
						record(project, err)
						continue
					}
					out = append(out, candidates...)
				case ManagerNPM, ManagerPNPM:
					candidates, err := discoverPackageJSONUpdateCandidates(project)
					if err != nil {
						record(project, err)
						continue
					}
					out = append(out, candidates...)
				case ManagerActions:
					candidates, err := discoverActionsUpdateCandidates(project)
					if err != nil {
						record(project, err)
						continue
					}
					out = append(out, candidates...)
				}
			}
		}
	}
	if imageManagers := imageUpdateManagers(managers); len(imageManagers) > 0 {
		if managerSet(imageManagers)[ManagerImage] && filter.Matcher.IsEmpty() {
			bases, err := discoverDockerfileCandidates(absPath)
			if err != nil {
				record(Project{Manager: ManagerImage, File: absPath, Dir: absPath}, err)
			}
			for _, base := range bases {
				matched, _ := collections.MatchItem(base.Name, filter.ImagePatterns...)
				if len(filter.ImagePatterns) == 0 || matched {
					out = append(out, base)
				}
			}
		}
		candidates, err := discoverImageUpdateCandidates(absPath, imageManagers, filter)
		if err != nil {
			if !defaultManagers || len(out) == 0 {
				if packageErr != nil && defaultManagers {
					packageErr = nil
				}
				record(Project{Manager: imageManagers[0], File: absPath, Dir: absPath}, err)
			}
		} else {
			out = append(out, candidates...)
		}
	}
	if len(out) == 0 && packageErr != nil {
		return nil, packageErr
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w or image/chart targets found under %s", ErrNoDependencies, absPath)
	}
	relativizeUpdateCandidateFiles(out)
	for _, c := range out {
		if c.discoveryError != "" {
			reports = append(reports, failedUpdatePlan(c, c.discoveryError))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].less(out[j])
	})
	_, failure := finishUpdate(reports)
	return out, failure
}

func relativizeUpdateCandidateFiles(candidates []UpdateCandidate) {
	for i := range candidates {
		candidates[i].File = cwdRelativePath(candidates[i].File)
	}
}

func cwdRelativePath(path string) string {
	if strings.TrimSpace(path) == "" {
		return path
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return filepath.ToSlash(absPath)
	}
	rel, err := filepath.Rel(cwd, absPath)
	if err != nil {
		return filepath.ToSlash(absPath)
	}
	if rel == "." {
		return filepath.ToSlash(filepath.Base(absPath))
	}
	return filepath.ToSlash(rel)
}

func discoverGoUpdateCandidates(project Project, includeIndirect bool) ([]UpdateCandidate, error) {
	data, err := os.ReadFile(filepath.Join(project.Dir, "go.mod"))
	if err != nil {
		return nil, err
	}
	file, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		return nil, err
	}
	if file.Module == nil {
		return nil, fmt.Errorf("%s: missing module directive", project.File)
	}
	goMod := filepath.Join(project.Dir, "go.mod")
	ws, err := findGoWorkspace(project.Dir)
	if err != nil {
		return nil, err
	}
	var out []UpdateCandidate
	for _, req := range file.Require {
		if req.Indirect && !includeIndirect {
			continue
		}
		out = append(out, UpdateCandidate{
			Indirect: req.Indirect,
			Manager:  ManagerGo,
			Name:     req.Mod.Path,
			Current:  req.Mod.Version,
			Scope:    "require",
			File:     goMod,
			Dir:      project.Dir,
			local:    goLocalSource(goMod, file, ws, req.Mod.Path, req.Mod.Version),
		})
	}
	return out, nil
}

func discoverPackageJSONUpdateCandidates(project Project) ([]UpdateCandidate, error) {
	path := filepath.Join(project.Dir, "package.json")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var pkg packageJSON
	if err := json.Unmarshal(data, &pkg); err != nil {
		return nil, err
	}
	var workspace *pnpm.Workspace
	var npmWorkspace *npm.Workspace
	if project.Manager == ManagerNPM {
		npmWorkspace, err = npm.Find(project.Dir)
		if err != nil {
			return nil, err
		}
	}
	if project.Manager == ManagerPNPM {
		workspace, err = pnpm.Find(project.Dir)
		if err != nil {
			return nil, err
		}
	}
	sections := []struct {
		scope string
		deps  map[string]string
	}{
		{"dependencies", pkg.Dependencies},
		{"devDependencies", pkg.DevDependencies},
		{"optionalDependencies", pkg.OptionalDependencies},
		{"peerDependencies", pkg.PeerDependencies},
	}
	var out []UpdateCandidate
	for _, section := range sections {
		keys := make([]string, 0, len(section.deps))
		for name := range section.deps {
			keys = append(keys, name)
		}
		sort.Strings(keys)
		for _, name := range keys {
			current := strings.TrimSpace(section.deps[name])
			candidate := UpdateCandidate{
				npmWorkspace: npmWorkspace,
				Manager:      project.Manager,
				Name:         name,
				Current:      current,
				Scope:        section.scope,
				File:         path,
				Dir:          project.Dir,
				workspace:    workspace,
			}
			if isLocalPackageSpec(current) {
				candidate.local, err = npmLocalSource(path, name, current)
				if err != nil {
					candidate.discoveryError = err.Error()
				}
				out = append(out, candidate)
				continue
			}
			if isLocalUpdateSpec(current) {
				continue
			}
			if strings.HasPrefix(current, "catalog:") {
				if workspace == nil {
					return nil, fmt.Errorf("%s: %s requires a pnpm workspace", path, current)
				}
				candidate.catalog, err = workspace.Resolve(name, current)
				if err != nil {
					return nil, err
				}
				candidate.Current = candidate.catalog.Current
				candidate.consumers, err = candidate.catalog.Consumers()
				if err != nil {
					return nil, err
				}
			}
			spec, err := nodespec.Parse(name, candidate.Current)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			if spec.Alias {
				candidate.PackageName = spec.PackageName
				candidate.Current = spec.Version
				candidate.alias = &spec
			}
			gitSpec, isGit, err := parseNodeGitSpec(candidate.Current)
			if err != nil {
				return nil, fmt.Errorf("%s: %s: %w", path, name, err)
			}
			if isGit {
				candidate.git = &gitSpec
			}
			if npmWorkspace != nil && candidate.alias == nil && candidate.git == nil {
				local, err := npmWorkspace.LocalDependency(name, candidate.Current)
				if err != nil {
					return nil, err
				}
				if local {
					continue
				}
			}
			candidate.override = envOverrideFor(candidate.packageName())
			out = append(out, candidate)
		}
	}
	return out, nil
}

func filterUpdateCandidates(candidates []UpdateCandidate, patterns []string) []UpdateCandidate {
	out := make([]UpdateCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.conflictFailure || candidate.matches(patterns) {
			out = append(out, candidate)
		}
	}
	return out
}

// version math, candidate matching, manager helpers, plan rendering, version
// resolution, apply, and prompts live in update_version.go, update_match.go,
// update_plan.go, update_resolve.go, update_apply.go, and update_prompt.go.
