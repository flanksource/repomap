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

// cluster is a throwaway cluster this process created. kubectl runs inside its
// node through docker exec, so it works with a remote Docker host, matches the
// server's version, and leaves the caller's kubeconfig alone.
type cluster struct {
	tools    *Tools
	provider string
	name     string
	// scratch is the kubeconfig kind insists on writing somewhere.
	scratch    string
	node       string
	kubeconfig string // path inside the node
	contexts   map[string]string
}

func createCluster(ctx context.Context, tools *Tools, repo string, target Target, dir string) (*cluster, error) {
	suffix := make([]byte, 3)
	if _, err := rand.Read(suffix); err != nil {
		return nil, err
	}
	c := &cluster{tools: tools, provider: target.Cluster, name: "repomap-" + hex.EncodeToString(suffix), scratch: filepath.Join(dir, "kubeconfig"), contexts: map[string]string{}}
	c.node, c.kubeconfig = c.name+"-control-plane", "/etc/kubernetes/admin.conf"
	if c.provider == "k3d" {
		c.node, c.kubeconfig = "k3d-"+c.name+"-server-0", "/etc/rancher/k3s/k3s.yaml"
	}
	err := c.create(ctx, repo, target)
	if err == nil {
		err = c.ready(ctx)
	}
	if err != nil {
		c.delete(ctx)
		return nil, fmt.Errorf("create %s cluster for %s: %w", target.Cluster, target.Name, err)
	}
	return c, nil
}

func (c *cluster) create(ctx context.Context, repo string, target Target) error {
	if c.provider == "kind" {
		_, err := c.tools.run(ctx, command{tool: "kind", timeout: clusterTimeout, args: []string{
			"create", "cluster", "--name", c.name, "--image", "kindest/node:" + target.Version, "--kubeconfig", c.scratch, "--wait", "3m",
		}})
		return err
	}
	args := []string{
		"cluster", "create", c.name, "--image", "rancher/k3s:" + target.Version, "--no-lb", "--wait", "--timeout", "4m",
		"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false",
	}
	if target.K3sConfig != "" {
		data, err := os.ReadFile(filepath.Join(repo, target.K3sConfig))
		if err != nil {
			return err
		}
		flags, err := k3sFlags(data)
		if err != nil {
			return fmt.Errorf("%s: %w", target.K3sConfig, err)
		}
		for _, flag := range flags {
			args = append(args, "--k3s-arg", flag+"@server:0")
		}
	}
	_, err := c.tools.run(ctx, command{tool: "k3d", timeout: clusterTimeout, args: args})
	return err
}

// ready waits until the API server answers and has created its own namespaces.
func (c *cluster) ready(ctx context.Context) error {
	deadline := time.Now().Add(2 * time.Minute)
	for {
		_, err := c.kubectl(ctx, "", "", "get", "serviceaccount", "default", "--namespace", "default")
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("API server is not ready: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// k3sFlags converts a k3s config.yaml, whose keys are the server's flags, into
// those flags. Mounting the file instead needs a Docker host that can see it.
func k3sFlags(config []byte) ([]string, error) {
	var values map[string]any
	if err := yaml.Unmarshal(config, &values); err != nil {
		return nil, err
	}
	var flags []string
	for _, key := range sortedKeys(values) {
		list, ok := values[key].([]any)
		if !ok {
			list = []any{values[key]}
		}
		for _, value := range list {
			flags = append(flags, fmt.Sprintf("--%s=%v", key, value))
		}
	}
	return flags, nil
}

// delete removes the cluster even when ctx was cancelled.
func (c *cluster) delete(ctx context.Context) {
	args := []string{"cluster", "delete", c.name}
	if c.provider == "kind" {
		args = []string{"delete", "cluster", "--name", c.name, "--kubeconfig", c.scratch}
	}
	if _, err := c.tools.run(context.WithoutCancel(ctx), command{tool: c.provider, args: args, timeout: 2 * time.Minute}); err != nil {
		logger.Errorf("delete throwaway cluster %s: %v", c.name, err)
	}
}

// kubectl runs in the node with namespace as the default for objects that set
// none. A --namespace flag would instead reject objects that set another one.
func (c *cluster) kubectl(ctx context.Context, namespace, stdin string, args ...string) (string, error) {
	kubeconfig, err := c.context(ctx, namespace)
	if err != nil {
		return "", err
	}
	return c.exec(ctx, stdin, append([]string{"kubectl", "--kubeconfig", kubeconfig}, args...)...)
}

func (c *cluster) context(ctx context.Context, namespace string) (string, error) {
	if namespace == "" {
		return c.kubeconfig, nil
	}
	if file, ok := c.contexts[namespace]; ok {
		return file, nil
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
