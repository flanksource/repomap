package main

import (
	"github.com/spf13/cobra"

	"github.com/flanksource/repomap/deps"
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
			server := &uir.Server{Facts: deps.Facts, Version: version}
			return server.Serve(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout())
		},
	})
}
