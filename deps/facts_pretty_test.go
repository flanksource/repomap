package deps

import (
	"encoding/json"
	"strings"

	"github.com/flanksource/clicky"
	"github.com/flanksource/repomap/kubernetes"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("repository facts rendering", func() {
	It("groups declarations by file and resolves image and advisory references without changing JSON", func() {
		loc := Location{File: "apps/web.yaml", StartLine: 12, StartColumn: 18}
		facts := &FactSet{
			Root:      FactRoot{Dir: "/src/acme", Commit: "123456789abcdef", Dirty: true},
			Manifests: []FactManifest{{Path: loc.File, SHA256: "abcd0123456789"}},
			Dependencies: []FactDependency{
				{ID: "internal-id", Manager: ManagerImage, Name: "registry.example.com/team/web", Version: "1.0", Direct: true, Location: &loc},
				{Name: "transitive", Manager: ManagerNPM, Indirect: true, Project: "client"},
			},
			Resources: []FactResource{{
				Ref: kubernetes.KubernetesRef{Kind: "Deployment", Name: "web"}, Location: loc,
				Containers: []FactContainer{{Name: "server", Location: loc, Images: []string{"internal-id"}}},
			}},
			SecurityUpdates: []FactSecurity{{DependencyID: "internal-id", Severity: "high", CVE: "CVE-2025-1234", CurrentVersion: "1.0", TargetVersion: "1.1", Location: loc}},
			Warnings:        []Warning{{Manager: ManagerGo, Message: "offline scan"}},
		}
		expected, err := json.Marshal(facts)
		Expect(err).NotTo(HaveOccurred())
		output, err := clicky.Format(facts, clicky.FormatOptions{Format: "pretty", NoColor: true})
		Expect(err).NotTo(HaveOccurred())
		for _, fragment := range []string{"acme", "12345678", "dirty", "apps/web.yaml", "12:18", "Deployment/web", "server", "registry.example.com/team/web", "transitive", "HIGH", "CVE-2025-1234", "1.0 → 1.1", "offline scan"} {
			Expect(output).To(ContainSubstring(fragment))
		}
		Expect(output).NotTo(ContainSubstring("internal-id"))
		Expect(strings.Count(output, "registry.example.com/team/web")).To(Equal(2), "once in security and once beside the container")
		encoded, err := clicky.Format(facts, clicky.FormatOptions{Format: "json"})
		Expect(err).NotTo(HaveOccurred())
		Expect(encoded).To(MatchJSON(expected))
	})
})
