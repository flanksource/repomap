package flux

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/flanksource/commons/logger"
	"sigs.k8s.io/yaml"
)

const clusterTimeout = 6 * time.Minute

// cluster is a throwaway cluster this process created, reached without the
// caller's kubeconfig. For one in Docker, kubectl runs inside its node through
// docker exec, so it works with a remote Docker host and matches the server.
type cluster struct {
	tools    *Tools
	provider string
	name     string
	// scratch is the kubeconfig kind insists on writing somewhere.
	scratch    string
	node       string
	kubeconfig string // path inside the node
	// server is set instead of node for a kube-apiserver.
	server   *apiServer
	contexts map[string]string
}

func createCluster(ctx context.Context, tools *Tools, repo string, target Target, dir string) (*cluster, error) {
	suffix := make([]byte, 3)
	if _, err := rand.Read(suffix); err != nil {
		return nil, err
	}
	c := &cluster{tools: tools, provider: target.provider(), name: "repomap-" + hex.EncodeToString(suffix), scratch: filepath.Join(dir, "kubeconfig"), contexts: map[string]string{}}
	c.node, c.kubeconfig = c.name+"-control-plane", "/etc/kubernetes/admin.conf"
	if c.provider == ClusterK3d {
		c.node, c.kubeconfig = "k3d-"+c.name+"-server-0", "/etc/rancher/k3s/k3s.yaml"
	}
	err := c.create(ctx, repo, target)
	if err == nil {
		err = c.ready(ctx)
	}
	if err != nil {
		c.delete(ctx)
		return nil, fmt.Errorf("create %s cluster for %s: %w", c.provider, target.Name, err)
	}
	return c, nil
}

func (c *cluster) create(ctx context.Context, repo string, target Target) error {
	var config map[string][]string
	if target.K3sConfig != "" {
		data, err := os.ReadFile(filepath.Join(repo, target.K3sConfig))
		if err != nil {
			return err
		}
		if config, err = k3sConfig(data); err != nil {
			return fmt.Errorf("%s: %w", target.K3sConfig, err)
		}
	}
	switch c.provider {
	case ClusterAPIServer:
		var args []string
		for _, arg := range config["kube-apiserver-arg"] {
			args = append(args, "--"+arg)
		}
		var err error
		c.server, err = startAPIServer(ctx, c.tools, filepath.Dir(c.scratch), target.Version, args)
		return err
	case ClusterKind:
		_, err := c.tools.run(ctx, command{tool: "kind", timeout: clusterTimeout, args: []string{
			"create", "cluster", "--name", c.name, "--image", "kindest/node:" + target.Version, "--kubeconfig", c.scratch, "--wait", "3m",
		}})
		return err
	}
	args := []string{
		"cluster", "create", c.name, "--image", "rancher/k3s:" + target.Version, "--no-lb", "--wait", "--timeout", "4m",
		"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false",
	}
	for _, key := range sortedKeys(config) {
		for _, value := range config[key] {
			args = append(args, "--k3s-arg", fmt.Sprintf("--%s=%s@server:0", key, value))
		}
	}
	_, err := c.tools.run(ctx, command{tool: "k3d", timeout: clusterTimeout, args: args})
	return err
}

// ready waits until the API server answers and has created what every cluster
// starts with.
func (c *cluster) ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	// The last thing a cluster creates: a controller's doing, except on a
	// kube-apiserver, which has none.
	last, interval := []string{"get", "serviceaccount", "default", "--namespace", "default"}, 2*time.Second
	if c.server != nil {
		last, interval = []string{"get", "namespace", "default", "kube-system"}, 200*time.Millisecond
		for _, process := range c.server.processes {
			go func() {
				select {
				case <-process.exited:
					cancel()
				case <-ctx.Done():
				}
			}()
		}
	}
	check := func() error {
		if c.server != nil {
			if err := c.server.failed(); err != nil {
				return err
			}
		}
		if ctx.Err() != nil {
			return fmt.Errorf("API server is not ready: %w", ctx.Err())
		}
		return nil
	}
	for {
		if err := check(); err != nil {
			return err
		}
		_, err := c.kubectl(ctx, "", "", last...)
		if err == nil {
			return check()
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", check(), err)
		case <-time.After(interval):
		}
	}
}

// k3sConfig reads a k3s config.yaml, whose keys are the server's flags. They are
// passed as flags, because mounting it needs a Docker host that can see the file.
func k3sConfig(data []byte) (map[string][]string, error) {
	var values map[string]any
	if err := yaml.Unmarshal(data, &values); err != nil {
		return nil, err
	}
	config := map[string][]string{}
	for key, value := range values {
		list, ok := value.([]any)
		if !ok {
			list = []any{value}
		}
		for _, item := range list {
			config[key] = append(config[key], fmt.Sprint(item))
		}
	}
	return config, nil
}

// delete removes the cluster even when ctx was cancelled.
func (c *cluster) delete(ctx context.Context) {
	if c.provider == ClusterAPIServer {
		if c.server != nil {
			c.server.stop()
		}
		return
	}
	args := []string{"cluster", "delete", c.name}
	if c.provider == ClusterKind {
		args = []string{"delete", "cluster", "--name", c.name, "--kubeconfig", c.scratch}
	}
	if _, err := c.tools.run(context.WithoutCancel(ctx), command{tool: c.provider, args: args, timeout: 2 * time.Minute}); err != nil {
		logger.Errorf("delete throwaway cluster %s: %v", c.name, err)
	}
}

// kubectl runs with namespace as the default for objects that set
// none. A --namespace flag would instead reject objects that set another one.
func (c *cluster) kubectl(ctx context.Context, namespace, stdin string, args ...string) (string, error) {
	kubeconfig, err := c.context(ctx, namespace)
	if err != nil {
		return "", err
	}
	args = append([]string{"--kubeconfig", kubeconfig}, args...)
	if c.server != nil {
		return execute(ctx, c.server.kubectl, command{tool: "kubectl", stdin: stdin, args: args}, nil)
	}
	return c.exec(ctx, stdin, append([]string{"kubectl"}, args...)...)
}

func (c *cluster) context(ctx context.Context, namespace string) (string, error) {
	if file, ok := c.contexts[namespace]; ok {
		return file, nil
	}
	if c.server != nil {
		file, err := c.server.writeKubeconfig(namespace)
		if err == nil {
			c.contexts[namespace] = file
		}
		return file, err
	}
	if namespace == "" {
		return c.kubeconfig, nil
	}
	file := "/tmp/kubeconfig-" + namespace
	if _, err := c.exec(ctx, "", "cp", c.kubeconfig, file); err != nil {
		return "", err
	}
	if _, err := c.exec(ctx, "", "kubectl", "--kubeconfig", file, "config", "set-context", "--current", "--namespace", namespace); err != nil {
		return "", err
	}
	c.contexts[namespace] = file
	return file, nil
}

func (c *cluster) exec(ctx context.Context, stdin string, args ...string) (string, error) {
	return execute(ctx, "docker", command{tool: "docker", stdin: stdin, args: append([]string{"exec", "--interactive", c.node}, args...)}, nil)
}

// version is what the server reports, which can differ from the one asked for:
// macOS has kube-apiserver builds of .0 releases only.
func (c *cluster) version(ctx context.Context) (string, error) {
	out, err := c.kubectl(ctx, "", "", "get", "--raw", "/version")
	if err != nil {
		return "", err
	}
	var info struct {
		GitVersion string `json:"gitVersion"`
	}
	err = yaml.Unmarshal([]byte(out), &info)
	return info.GitVersion, err
}
