package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/flanksource/commons/logger"
	"github.com/spf13/cobra"

	"github.com/flanksource/repomap"
	"github.com/flanksource/repomap/deps"
	"github.com/flanksource/repomap/flux"
	"github.com/flanksource/repomap/uir"
)

func init() {
	rootCmd.AddCommand(&cobra.Command{
		Use:   "uir",
		Short: "Serve the uir producer protocol (JSON-RPC over stdio)",
		Long: `Serve newline-delimited JSON-RPC 2.0 on stdin/stdout so uir can import this repository's
dependency, security and Kubernetes facts as a publication (protocol uir-producer/1).

Methods: initialize, publication {path, security}, shutdown. Only responses are written to
stdout; logs and progress go to stderr.`,
		Args:   cobra.NoArgs,
		Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			facts := func(ctx context.Context, path string, opts deps.FactsOptions) (*deps.FactSet, error) {
				opts.References = fluxReferences
				return deps.Facts(ctx, path, opts)
			}
			server := &uir.Server{Facts: facts, Version: version}
			return server.Serve(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout())
		},
	})
}

// fluxReferences renders every target of a repository with a flux config and
// lists what the deployed objects refer to. Other repositories have none.
func fluxReferences(ctx context.Context, root string) ([]deps.FactReference, error) {
	conf, err := repomap.GetConf(root)
	if err != nil || len(conf.Flux) == 0 {
		return nil, err
	}
	repo, config, tools, err := loadFlux(root)
	if err != nil {
		return nil, err
	}
	targets, err := hosts(config, "")
	if err != nil {
		return nil, err
	}
	var out []deps.FactReference
	for _, target := range targets {
		renderings, err := flux.Render(ctx, tools, config, repo, "", target)
		if err != nil {
			return nil, err
		}
		for _, rendering := range renderings {
			if err := rendering.Failed(); err != nil {
				logger.Warnf("%s: references may be incomplete: %v", rendering.Target, err)
			}
		}
		located, err := flux.LocateReferences(repo, renderings)
		if err != nil {
			return nil, err
		}
		for cluster, references := range located {
			for _, reference := range references {
				fact := deps.FactReference{Kind: reference.Kind, Cluster: cluster, To: reference.Reference.To, Missing: reference.Missing}
				from, err := factResource(repo, reference.From)
				if err != nil {
					return nil, err
				}
				fact.From = *from
				if reference.To != nil {
					if fact.Target, err = factResource(repo, *reference.To); err != nil {
						return nil, err
					}
				}
				out = append(out, fact)
			}
		}
	}
	key := func(r deps.FactReference) string {
		return strings.Join([]string{r.Cluster, r.Kind, r.From.Location.File, r.From.Ref.Name, r.To}, "\x00")
	}
	sort.SliceStable(out, func(i, j int) bool { return key(out[i]) < key(out[j]) })
	// Several objects of one chart can need the same thing.
	return slices.CompactFunc(out, func(a, b deps.FactReference) bool {
		return key(a) == key(b) && a.From.Location == b.From.Location
	}), nil
}

func factResource(repo string, declaration flux.Declaration) (*deps.FactResource, error) {
	data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(declaration.File)))
	if err != nil {
		return nil, err
	}
	return deps.NewFactResource(declaration.File, declaration.Ref, data)
}
