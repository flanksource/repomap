package flux

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/exec"
	"sigs.k8s.io/yaml"
)

// guard runs a command until it exits or the pipe on stdin closes, which the
// kernel does when this process dies, however it dies.
const guard = `exec 3<&0
"$@" </dev/null 3<&- &
pid=$!
{ read -r _ <&3; kill -9 $pid; } >/dev/null 2>&1 &
watcher=$!
wait $pid
code=$?
kill $watcher 2>/dev/null
exit $code`

// apiServer is a kube-apiserver and its etcd on loopback ports, for which this
// process generated every credential.
type apiServer struct {
	dir   string
	url   string
	token string
	// The processes read from read, and live while hold is open.
	read, hold *os.File
	processes  map[string]*serverProcess
}

type serverProcess struct {
	*exec.Process
	exited chan struct{}
}

func startAPIServer(ctx context.Context, tools *Tools, dir, version string, extraArgs []string) (*apiServer, error) {
	etcd, err := tools.path(ctx, "etcd", tools.versions["etcd"])
	if err != nil {
		return nil, err
	}
	binary, err := tools.path(ctx, "kube-apiserver", apiServerBuild(runtime.GOOS, version))
	if err != nil {
		return nil, err
	}
	ports, err := freePorts(3)
	if err != nil {
		return nil, err
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return nil, err
	}
	s := &apiServer{dir: dir, token: hex.EncodeToString(token), url: "https://127.0.0.1:" + ports[0], processes: map[string]*serverProcess{}}
	key, tokens := filepath.Join(dir, "service-account.key"), filepath.Join(dir, "tokens.csv")
	if err := writeKey(key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(tokens, []byte(s.token+",repomap,repomap,system:masters\n"), 0o600); err != nil {
		return nil, err
	}

	read, hold, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	s.read, s.hold = read, hold
	client, peer := "http://127.0.0.1:"+ports[1], "http://127.0.0.1:"+ports[2]
	s.start(etcd, "--data-dir", filepath.Join(dir, "etcd"), "--unsafe-no-fsync", "--log-level", "error",
		"--listen-client-urls", client, "--advertise-client-urls", client,
		"--listen-peer-urls", peer, "--initial-advertise-peer-urls", peer, "--initial-cluster", "default="+peer)
	s.start(binary, append([]string{
		"--etcd-servers", client, "--secure-port", ports[0], "--bind-address", "127.0.0.1",
		// Loopback cannot be an endpoint of the kubernetes Service.
		"--advertise-address", "127.0.0.1", "--endpoint-reconciler-type", "none",
		"--cert-dir", filepath.Join(dir, "certs"), "--token-auth-file", tokens,
		"--service-account-issuer", "https://kubernetes.default.svc", "--service-account-key-file", key, "--service-account-signing-key-file", key,
		"--service-cluster-ip-range", "10.96.0.0/12", "--authorization-mode", "RBAC", "--allow-privileged=true",
		// It rejects Pods whose ServiceAccount does not exist yet, and nothing here
		// creates the default ones.
		"--disable-admission-plugins", "ServiceAccount",
	}, extraArgs...)...)
	return s, nil
}

func (s *apiServer) start(binary string, args ...string) {
	process := &serverProcess{
		Process: clicky.Exec("/bin/sh", append([]string{"-c", guard, "sh", binary}, args...)...).WithoutShell().WithStdin(s.read),
		exited:  make(chan struct{}),
	}
	s.processes[filepath.Base(binary)] = process
	started := make(chan struct{})
	go func() {
		defer close(process.exited)
		close(started)
		process.Run()
	}()
	<-started
}

// failed reports a process that exited, with the end of its log.
func (s *apiServer) failed() error {
	for name, process := range s.processes {
		select {
		case <-process.exited:
			lines := strings.Split(strings.TrimSpace(process.GetStderr()), "\n")
			return fmt.Errorf("%s exited: %s", name, strings.Join(lines[max(0, len(lines)-5):], "\n"))
		default:
		}
	}
	return nil
}

func (s *apiServer) stop() {
	_ = s.hold.Close()
	for _, process := range s.processes {
		<-process.exited
	}
	_ = s.read.Close()
}

// apiServerBuild is the build of version that exists for goos. Kubernetes
// releases kube-apiserver for Linux; the builds for others come from envtest,
// which has the first patch of each minor version.
func apiServerBuild(goos, version string) string {
	if parts := strings.Split(version, "."); goos != "linux" && len(parts) == 3 {
		return parts[0] + "." + parts[1] + ".0"
	}
	return version
}

// writeKubeconfig writes a kubeconfig whose default namespace is namespace. It
// trusts only the certificate the server generated for itself.
func (s *apiServer) writeKubeconfig(namespace string) (string, error) {
	named := func(key string, value map[string]any) []any {
		return []any{map[string]any{"name": "repomap", key: value}}
	}
	data, err := yaml.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "Config", "current-context": "repomap",
		"clusters": named("cluster", map[string]any{"server": s.url, "certificate-authority": filepath.Join(s.dir, "certs", "apiserver.crt")}),
		"users":    named("user", map[string]any{"token": s.token}),
		"contexts": named("context", map[string]any{"cluster": "repomap", "user": "repomap", "namespace": firstNonEmpty(namespace, "default")}),
	})
	if err != nil {
		return "", err
	}
	file := filepath.Join(s.dir, "kubeconfig-"+firstNonEmpty(namespace, "default"))
	return file, os.WriteFile(file, data, 0o600)
}

func writeKey(file string) error {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	return os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600)
}

// freePorts holds every port until all are chosen, so they differ.
func freePorts(count int) ([]string, error) {
	var ports []string
	var errs []error
	for range count {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			errs = append(errs, err)
			break
		}
		defer func() { _ = listener.Close() }()
		_, port, err := net.SplitHostPort(listener.Addr().String())
		ports, errs = append(ports, port), append(errs, err)
	}
	return ports, errors.Join(errs...)
}
