package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flanksource/clicky"
	depgraph "github.com/flanksource/repomap/deps"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
)

func TestUpdateCLI(t *testing.T) {
	if os.Getenv("REPOMAP_UPDATE_TEST_PROCESS") == "1" {
		for i, arg := range os.Args {
			if arg == "--" {
				os.Args = append([]string{os.Args[0]}, os.Args[i+1:]...)
				break
			}
		}
		main()
		return
	}
	RegisterFailHandler(Fail)
	RunSpecs(t, "Dependency update command")
}

var _ = Describe("dependency update command", func() {
	It("binds -i to interactive dependency selection", func() {
		var got DepsUpdateOptions
		root := &cobra.Command{Use: "test"}
		deps := clicky.AddNamedCommandWithContext("deps", root, DepsOptions{}, func(_ context.Context, _ DepsOptions) (*depgraph.Export, error) {
			return &depgraph.Export{}, nil
		})
		clicky.AddNamedCommandWithContext("update", deps, DepsUpdateOptions{}, func(_ context.Context, opts DepsUpdateOptions) (any, error) {
			got = opts
			return nil, nil
		})
		root.SetArgs([]string{"deps", "update", "-i"})
		Expect(root.Execute()).To(Succeed())
		Expect(got.Interactive).To(BeTrue())
	})

	It("prints one JSON result document, retains stderr, and exits nonzero", func() {
		dir := GinkgoT().TempDir()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"acme-ui","dist-tags":{"latest":"1.0.0"},"versions":{"1.0.0":{"name":"acme-ui","version":"1.0.0"}}}`))
		}))
		DeferCleanup(server.Close)
		files := map[string]string{
			"package.json":        `{"name":"web","packageManager":"pnpm@11.22.0","dependencies":{"acme-ui":"1.0.0"}}`,
			"pnpm-workspace.yaml": "packages: ['.']\n",
			".npmrc":              "registry=" + server.URL + "\nfetch-retries=0\nstore-dir=" + filepath.Join(dir, ".tmp/store") + "\n",
		}
		for name, data := range files {
			Expect(os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644)).To(Succeed())
		}
		for _, args := range [][]string{{"init", "--quiet"}, {"add", "--", "package.json", "pnpm-workspace.yaml", ".npmrc"}} {
			out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
			Expect(err).NotTo(HaveOccurred(), string(out))
		}
		original, err := os.ReadFile(filepath.Join(dir, ".git/index"))
		Expect(err).NotTo(HaveOccurred())
		binary, err := os.Executable()
		Expect(err).NotTo(HaveOccurred())
		cmd := exec.Command(binary, "-test.run=TestUpdateCLI", "--", "deps", "update", "acme-ui", dir, "--version", "9.9.9", "--json", "--no-progress")
		cmd.Env = append(os.Environ(), "REPOMAP_UPDATE_TEST_PROCESS=1")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		Expect(cmd.Run()).To(HaveOccurred())
		var rows []map[string]any
		Expect(json.Unmarshal(stdout.Bytes(), &rows)).To(Succeed(), stdout.String()+stderr.String())
		Expect(rows).To(HaveLen(1))
		Expect(rows[0]["status"]).To(Equal("failed [1]"))
		Expect(rows[0]["error"]).To(ContainSubstring("9.9.9"))
		Expect(rows[0]["error"]).To(ContainSubstring("cwd"))
		Expect(rows[0]["error"]).To(ContainSubstring("NO_MATCHING_VERSION"))
		Expect(rows[0]["command"]).To(ContainSubstring("--workspace-root"))
		Expect(os.ReadFile(filepath.Join(dir, ".git/index"))).To(Equal(original))
	})

	It("prints a shared unmerged error once with recovery steps for --latest", func() {
		dir := GinkgoT().TempDir()
		var server *httptest.Server
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			name := strings.TrimPrefix(r.URL.Path, "/")
			versions := map[string]any{}
			for _, version := range []string{"1.0.0", "2.0.0"} {
				versions[version] = map[string]any{"name": name, "version": version, "dist": map[string]string{"tarball": server.URL + "/package-" + version + ".tgz"}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":      name,
				"dist-tags": map[string]string{"latest": "2.0.0"},
				"versions":  versions,
				"time":      map[string]string{"1.0.0": "2020-01-01T00:00:00Z", "2.0.0": "2020-01-02T00:00:00Z"},
			})
		}))
		DeferCleanup(server.Close)
		files := map[string]string{
			"package.json":   `{"name":"web","dependencies":{"@example/core":"1.0.0","@example/ui":"1.0.0"}}`,
			"pnpm-lock.yaml": "lockfileVersion: '9.0'\n",
			".npmrc":         "registry=" + server.URL + "\nfetch-retries=0\n",
		}
		for name, data := range files {
			Expect(os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644)).To(Succeed())
		}
		git := func(args ...string) string {
			out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
			Expect(err).NotTo(HaveOccurred(), string(out))
			return strings.TrimSpace(string(out))
		}
		git("init", "--quiet")
		git("add", "--", "package.json", "pnpm-lock.yaml", ".npmrc")
		hash := git("hash-object", "package.json")
		conflict := exec.Command("git", "-C", dir, "update-index", "--index-info")
		conflict.Stdin = strings.NewReader("0 0000000000000000000000000000000000000000\tpackage.json\n100644 " + hash + " 1\tpackage.json\n100644 " + hash + " 2\tpackage.json\n")
		Expect(conflict.Run()).To(Succeed())
		original, err := os.ReadFile(filepath.Join(dir, ".git/index"))
		Expect(err).NotTo(HaveOccurred())
		binary, err := os.Executable()
		Expect(err).NotTo(HaveOccurred())
		cmd := exec.Command(binary, "-test.run=TestUpdateCLI", "--", "deps", "update", dir, "--filter", "*example*", "--latest", "--markdown", "--no-progress")
		cmd.Env = append(os.Environ(), "REPOMAP_UPDATE_TEST_PROCESS=1")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		Expect(cmd.Run()).To(HaveOccurred())
		Expect(strings.Count(stderr.String(), "is unmerged")).To(Equal(1), stdout.String()+stderr.String())
		Expect(stdout.String()).To(ContainSubstring("@example/core"))
		Expect(stdout.String()).To(ContainSubstring("@example/ui"))
		Expect(stdout.String()).NotTo(ContainSubstring("is unmerged"))
		Expect(stderr.String()).To(ContainSubstring("git add -- 'package.json'"))
		Expect(stderr.String()).To(ContainSubstring("rerun the same repomap deps update command"))
		Expect(os.ReadFile(filepath.Join(dir, ".git/index"))).To(Equal(original))
		Expect(os.ReadFile(filepath.Join(dir, "package.json"))).To(Equal([]byte(files["package.json"])))
	})
})
