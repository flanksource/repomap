package flux

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("kube-apiserver", Label("integration"), func() {
	var tools *Tools
	BeforeEach(func() {
		var err error
		tools, err = NewTools(nil)
		Expect(err).NotTo(HaveOccurred())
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

	It("reports why a server did not start", func(ctx context.Context) {
		repo := GinkgoT().TempDir()
		write(repo, map[string]string{"k3s.yaml": "kube-apiserver-arg: [no-such-flag=1]\n"})
		_, err := createCluster(ctx, tools, repo, Target{Name: "host", Version: "v1.34.0", K3sConfig: "k3s.yaml"}, GinkgoT().TempDir())
		Expect(err).To(MatchError(ContainSubstring("unknown flag: --no-such-flag")))
	})

	It("notices at once that a server exited, and why", func() {
		read, hold, err := os.Pipe()
		Expect(err).NotTo(HaveOccurred())
		s := &apiServer{read: read, hold: hold, processes: map[string]*serverProcess{}}
		defer s.stop()
		s.start("/bin/sh", "-c", "echo no such flag >&2; exit 1")
		Eventually(s.failed, "5s").Should(MatchError("sh exited: no such flag"))
	})

	It("ends when the process holding its pipe is gone", func() {
		read, hold, err := os.Pipe()
		Expect(err).NotTo(HaveOccurred())
		pidFile := filepath.Join(GinkgoT().TempDir(), "pid")
		s := &apiServer{read: read, hold: hold, processes: map[string]*serverProcess{}}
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
