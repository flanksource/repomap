package flux

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("local provider boundaries", func() {
	It("rejects malformed local release versions", func() {
		for _, version := range []string{"../v1.34.0", "v1.34.0/..", `v1.34.0\bad`, "latest"} {
			cfg := Config{Source: "repo", Targets: []Target{{Name: "host", Roots: []string{"host"}, Version: version}}}
			Expect(cfg.Validate()).To(MatchError(ContainSubstring("version")), version)
		}
	})

	It("refuses cache symlinks at the version directory and binary", func(ctx context.Context) {
		const name, version = "kube-apiserver", "v1.34.0"
		platform := runtime.GOOS + "-" + runtime.GOARCH
		for _, suffix := range []string{"", filepath.Join(platform, name)} {
			tools := &Tools{cache: GinkgoT().TempDir()}
			outside := GinkgoT().TempDir()
			write(outside, map[string]string{filepath.Join(platform, name): "fixture"})
			Expect(os.Chmod(filepath.Join(outside, platform, name), 0o700)).To(Succeed())
			link := filepath.Join(tools.cache, name, version, suffix)
			Expect(os.MkdirAll(filepath.Dir(link), 0o700)).To(Succeed())
			Expect(os.Symlink(filepath.Join(outside, suffix), link)).To(Succeed())
			_, err := tools.path(ctx, name, version)
			Expect(err).To(HaveOccurred())
		}
	})

	It("rejects invalid namespaces before writing any kubeconfig", func() {
		s := &apiServer{dir: GinkgoT().TempDir()}
		for _, ns := range []string{"a/../other", "Bad", "-bad", "bad-", "a.b"} {
			_, err := s.writeKubeconfig(ns)
			Expect(err).To(HaveOccurred(), ns)
		}
		Expect(os.ReadDir(s.dir)).To(BeEmpty())
	})
})

var _ = Describe("kube-apiserver", Label("integration"), func() {
	var tools *Tools
	BeforeEach(func() {
		var err error
		tools, err = NewTools(nil)
		Expect(err).NotTo(HaveOccurred())
	})

	It("allows only this run's identity to access etcd", func(ctx context.Context) {
		dir := GinkgoT().TempDir()
		c, err := createCluster(ctx, tools, dir, Target{Name: "host", Version: "v1.34.0"}, dir)
		Expect(err).NotTo(HaveOccurred())
		defer c.delete(ctx)
		load := func(dir string) tls.Certificate {
			cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "etcd.crt"), filepath.Join(dir, "etcd.key"))
			Expect(err).NotTo(HaveOccurred())
			return cert
		}
		own := load(dir)
		otherDir := GinkgoT().TempDir()
		Expect(writeEtcdIdentity(filepath.Join(otherDir, "etcd.crt"), filepath.Join(otherDir, "etcd.key"))).To(Succeed())
		other := load(otherDir)
		health := func(trusted tls.Certificate, identities ...tls.Certificate) error {
			roots := x509.NewCertPool()
			roots.AddCert(trusted.Leaf)
			client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
				DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots, Certificates: identities, MinVersion: tls.VersionTLS12},
			}}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.server.etcdURL+"/health", nil)
			Expect(err).NotTo(HaveOccurred())
			resp, err := client.Do(req)
			if err != nil {
				return err
			}
			Expect(resp.Body.Close()).To(Succeed())
			Expect(resp.StatusCode).To(Equal(http.StatusOK))
			return nil
		}
		Expect(health(own, own)).To(Succeed())
		Expect(health(own)).To(HaveOccurred())
		Expect(health(own, other)).To(HaveOccurred())
		Expect(health(other, own)).To(MatchError(ContainSubstring("unknown authority")))
	})

	It("takes the API server's flags from a k3s config", func(ctx context.Context) {
		repo := GinkgoT().TempDir()
		write(repo, map[string]string{"k3s.yaml": "disable: [traefik]\nkube-apiserver-arg: [runtime-config=batch/v1=false]\nkubelet-arg: [max-pods=5]\n"})
		c, err := createCluster(ctx, tools, repo, Target{Name: "host", Version: "v1.34.0", K3sConfig: "k3s.yaml"}, GinkgoT().TempDir())
		Expect(err).NotTo(HaveOccurred())
		defer c.delete(ctx)
		versions, err := c.kubectl(ctx, "", "", "api-versions")
		Expect(err).NotTo(HaveOccurred())
		Expect(versions).To(ContainSubstring("apps/v1"))
		Expect(versions).NotTo(ContainSubstring("batch/v1"))
	})

	DescribeTable("asks for a build that exists", func(goos, version, build string) {
		Expect(apiServerBuild(goos, version)).To(Equal(build))
	},
		Entry("the exact version on Linux", "linux", "v1.33.6", "v1.33.6"),
		Entry("the first patch on macOS", "darwin", "v1.33.6", "v1.33.0"),
	)

	DescribeTable("rejects unsupported local flags before startup", func(ctx context.Context, flag string) {
		repo := GinkgoT().TempDir()
		write(repo, map[string]string{"k3s.yaml": "kube-apiserver-arg: [" + flag + "=1]\n"})
		_, err := createCluster(ctx, tools, repo, Target{Name: "host", Version: "v1.34.0", K3sConfig: "k3s.yaml"}, GinkgoT().TempDir())
		Expect(err).To(MatchError(ContainSubstring("unknown flag: --" + flag)))
	}, Entry("unknown", "no-such-flag"), Entry("listener", "bind-address"), Entry("storage", "etcd-servers-overrides"), Entry("credentials", "token-auth-file"))

	It("notices at once that a server exited, and why", func() {
		read, hold, err := os.Pipe()
		Expect(err).NotTo(HaveOccurred())
		s := &apiServer{read: read, hold: hold, processes: map[string]*serverProcess{}}
		defer s.stop()
		s.start("/bin/sh", "-c", "echo no such flag >&2; exit 1")
		Eventually(s.failed, "5s").Should(MatchError("sh exited: no such flag"))
		Expect((&cluster{server: s}).ready(context.Background())).To(MatchError("sh exited: no such flag"))
	})

	It("ends when the process holding its pipe is gone", func() {
		read, hold, err := os.Pipe()
		Expect(err).NotTo(HaveOccurred())
		pidFile := filepath.Join(GinkgoT().TempDir(), "pid")
		s := &apiServer{read: read, hold: hold, processes: map[string]*serverProcess{}}
		defer s.stop()
		s.start("/bin/sh", "-c", `echo $$ > "$0"; exec sleep 300`, pidFile)
		var pid int
		Eventually(func() error {
			data, err := os.ReadFile(pidFile)
			if err == nil {
				_, err = fmt.Sscan(string(data), &pid)
			}
			return err
		}, "5s").Should(Succeed())
		Expect(syscall.Kill(pid, 0)).To(Succeed())
		// The kernel closes both ends of a killed process.
		Expect(read.Close()).To(Succeed())
		Expect(hold.Close()).To(Succeed())
		Eventually(s.processes["sh"].exited, "5s").Should(BeClosed())
		Expect(syscall.Kill(pid, 0)).NotTo(Succeed())
	})
})
