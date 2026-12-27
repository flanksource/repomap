package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/api"
	"github.com/spf13/cobra"

	"github.com/flanksource/repomap"
	"github.com/flanksource/repomap/flux"
)

var fluxCmd = &cobra.Command{
	Use:   "flux",
	Short: "Render, dry-run and compare what Flux applies to each cluster",
	Long: `Work out what Flux would apply to each cluster in the flux.targets config, and check it.

Encrypted SOPS values are replaced by placeholders and never decrypted. flux, helm, kubectl, kind and
k3d are installed on first use at pinned versions.`,
}

type FluxTargetsOptions struct {
	Path   string `json:"path" args:"true" help:"Path inside the repository (defaults to current directory)"`
	Target string `json:"target,omitempty" flag:"target" help:"Only this target"`
}

func (FluxTargetsOptions) GetName() string { return "targets [path]" }

type FluxRenderOptions struct {
	Path   string `json:"path" args:"true" help:"Path inside the repository (defaults to current directory)"`
	Target string `json:"target" flag:"target" help:"Target to render" required:"true"`
	Output string `json:"output" flag:"output" short:"o" help:"Directory to write one manifest per component to" required:"true"`
}

func (FluxRenderOptions) GetName() string { return "render [path]" }

type FluxDryRunOptions struct {
	Path   string `json:"path" args:"true" help:"Path inside the repository (defaults to current directory)"`
	Target string `json:"target" flag:"target" help:"Target to dry-run" required:"true"`
	Keep   bool   `json:"keep,omitempty" flag:"keep" help:"Leave a kind or k3d cluster running, or a kube-apiserver until Ctrl-C"`
}

func (FluxDryRunOptions) GetName() string { return "dry-run [path]" }

func (FluxDryRunOptions) Help() api.Text {
	return clicky.Text(`Start a throwaway cluster, install the definitions and namespaces the target needs, and server-side
dry-run everything Flux would apply, including rendered HelmReleases. The cluster is deleted
afterwards. Your kubeconfig is neither read nor changed. A target's cluster is kube-apiserver (the
default, run locally with etcd), or kind or k3d, which need Docker.

EXAMPLES:
  repomap flux dry-run --target production
  repomap flux dry-run --target production --keep --format json=report.json`)
}

type FluxDiffOptions struct {
	Range  string `json:"range" args:"true" help:"BASE or BASE..HEAD; without HEAD the working tree is compared"`
	Target string `json:"target,omitempty" flag:"target" help:"Only this host target and what it deploys"`
}

func (FluxDiffOptions) GetName() string { return "diff <base[..head]>" }

type FluxSecretsOptions struct {
	Path string `json:"path" args:"true" help:"Path inside the repository (defaults to current directory)"`
}

func (FluxSecretsOptions) GetName() string { return "secrets [path]" }

func init() {
	rootCmd.AddCommand(fluxCmd)
	clicky.AddNamedCommandWithContext("targets", fluxCmd, FluxTargetsOptions{}, runFluxTargets).Short = "List what is deployed to each target"
	clicky.AddNamedCommandWithContext("render", fluxCmd, FluxRenderOptions{}, runFluxRender).Short = "Write the manifests Flux would apply to a target"
	clicky.AddNamedCommandWithContext("dry-run", fluxCmd, FluxDryRunOptions{}, runFluxDryRun).Short = "Dry-run a target against a throwaway cluster"
	clicky.AddNamedCommandWithContext("diff", fluxCmd, FluxDiffOptions{}, runFluxDiff).Short = "Compare what Flux would apply between two revisions"
	clicky.AddNamedCommandWithContext("secrets", fluxCmd, FluxSecretsOptions{}, runFluxSecrets).Short = "List Secrets committed without SOPS encryption"
}

// loadFlux returns the repository root, its flux config and the tools to use.
func loadFlux(path string) (string, flux.Config, *flux.Tools, error) {
	var config flux.Config
	if path == "" {
		path = "."
	}
	path, err := resolvePath(path)
	if err != nil {
		return "", config, nil, err
	}
	conf, err := repomap.GetConf(path)
	if err != nil {
		return "", config, nil, err
	}
	data, err := json.Marshal(conf.Flux)
	if err != nil {
		return "", config, nil, err
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return "", config, nil, fmt.Errorf("flux config: %w", err)
	}
	if err := config.Validate(); err != nil {
		return "", config, nil, err
	}
	tools, err := flux.NewTools(config.Tools)
	return conf.RepoPath(), config, tools, err
}

// hosts returns the targets to render for a selection: a child target is
// rendered through its parent.
func hosts(config flux.Config, name string) ([]flux.Target, error) {
	if name != "" {
		target, err := config.Target(name)
		if err == nil && target.Parent != "" {
			target, err = config.Target(target.Parent)
		}
		return []flux.Target{target}, err
	}
	var out []flux.Target
	for _, target := range config.Targets {
		if target.Parent == "" {
			out = append(out, target)
		}
	}
	return out, nil
}

// interruptible cancels on Ctrl-C, so a throwaway cluster is still deleted.
func interruptible(ctx context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
}

type fluxComponentRow struct {
	Target    string `json:"target" pretty:"label=Target"`
	Component string `json:"component" pretty:"label=Component"`
	Source    string `json:"source,omitempty" pretty:"label=Source"`
	Objects   int    `json:"objects" pretty:"label=Objects"`
	Status    string `json:"status" pretty:"label=Status"`
}

func runFluxTargets(ctx context.Context, opts FluxTargetsOptions) (any, error) {
	ctx, stop := interruptible(ctx)
	defer stop()
	repo, config, tools, err := loadFlux(opts.Path)
	if err != nil {
		return nil, err
	}
	selected, err := hosts(config, opts.Target)
	if err != nil {
		return nil, err
	}
	var rows []fluxComponentRow
	for _, host := range selected {
		renderings, err := flux.Render(ctx, tools, config, repo, "", host)
		if err != nil {
			return nil, err
		}
		for _, target := range config.Targets {
			rendering := renderings[target.Name]
			if rendering == nil || (opts.Target != "" && opts.Target != target.Name) {
				continue
			}
			for _, component := range rendering.Components {
				status := "ok"
				if component.Skipped != "" {
					status = "skipped: " + component.Skipped
				} else if component.Error != "" {
					status = "failed: " + component.Error
				}
				rows = append(rows, fluxComponentRow{target.Name, component.ID, component.Source, len(component.Objects), status})
			}
		}
	}
	return rows, nil
}

func runFluxRender(ctx context.Context, opts FluxRenderOptions) (any, error) {
	ctx, stop := interruptible(ctx)
	defer stop()
	repo, config, tools, err := loadFlux(opts.Path)
	if err != nil {
		return nil, err
	}
	selected, err := hosts(config, opts.Target)
	if err != nil {
		return nil, err
	}
	renderings, err := flux.Render(ctx, tools, config, repo, "", selected[0])
	if err != nil {
		return nil, err
	}
	rendering := renderings[opts.Target]
	for _, component := range rendering.Components {
		if len(component.Objects) == 0 {
			continue
		}
		data, err := flux.MarshalObjects(component.Objects)
		if err != nil {
			return nil, err
		}
		file := filepath.Join(opts.Output, strings.Trim(strings.NewReplacer("/", "_").Replace(component.ID), "_")+".yaml")
		if err := os.MkdirAll(opts.Output, 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(file, data, 0o644); err != nil {
			return nil, err
		}
	}
	return rendering, rendering.Failed()
}

func runFluxDryRun(ctx context.Context, opts FluxDryRunOptions) (any, error) {
	ctx, stop := interruptible(ctx)
	defer stop()
	repo, config, tools, err := loadFlux(opts.Path)
	if err != nil {
		return nil, err
	}
	target, err := config.Target(opts.Target)
	if err != nil {
		return nil, err
	}
	report, err := flux.DryRun(ctx, tools, config, target, flux.DryRunOptions{Repo: repo, Keep: opts.Keep})
	if err != nil {
		return nil, err
	}
	return report, report.Err()
}

func runFluxDiff(ctx context.Context, opts FluxDiffOptions) (any, error) {
	ctx, stop := interruptible(ctx)
	defer stop()
	base, head, ranged := strings.Cut(opts.Range, "..")
	if base == "" || (ranged && head == "") {
		return nil, errors.New("expected BASE or BASE..HEAD")
	}
	repo, config, tools, err := loadFlux("")
	if err != nil {
		return nil, err
	}
	selected, err := hosts(config, opts.Target)
	if err != nil {
		return nil, err
	}
	type result struct {
		Changes []flux.Change `json:"changes"`
		Notices []string      `json:"notices,omitempty"`
	}
	var out result
	for _, host := range selected {
		changes, notices, err := flux.Diff(ctx, tools, config, repo, base, head, host)
		if err != nil {
			return nil, err
		}
		out.Changes = append(out.Changes, changes...)
		out.Notices = append(out.Notices, notices...)
	}
	return out, nil
}

func runFluxSecrets(_ context.Context, opts FluxSecretsOptions) (any, error) {
	if opts.Path == "" {
		opts.Path = "."
	}
	path, err := resolvePath(opts.Path)
	if err != nil {
		return nil, err
	}
	return flux.PlainSecrets(path)
}
