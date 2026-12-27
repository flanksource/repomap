package flux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/commons/logger"
)

// Failure is one object, or a whole component, the cluster would not accept.
type Failure struct {
	Component string `json:"component"`
	Object    string `json:"object,omitempty"`
	File      string `json:"file,omitempty"`
	Line      int    `json:"line,omitempty"`
	Message   string `json:"message"`
}

// SkippedItem is something an exception left out.
type SkippedItem struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// DryRunReport is the result of dry-running one target.
type DryRunReport struct {
	Target     string        `json:"target"`
	Cluster    string        `json:"cluster"`
	Components int           `json:"components"`
	Objects    int           `json:"objects"`
	Failures   []Failure     `json:"failures,omitempty"`
	Skipped    []SkippedItem `json:"skipped,omitempty"`
	Notices    []string      `json:"notices,omitempty"`
	Duration   string        `json:"duration"`
}

type DryRunOptions struct {
	Repo string
	// Keep leaves a kind or k3d cluster running, and a kube-apiserver until ctx is
	// done, and logs how to reach it.
	Keep bool
}

// DryRun creates a cluster for target, installs the definitions and namespaces
// the objects depend on, and server-side dry-runs everything else.
func DryRun(ctx context.Context, tools *Tools, config Config, target Target, opts DryRunOptions) (*DryRunReport, error) {
	started := time.Now()
	host := target
	if target.Parent != "" {
		var err error
		if host, err = config.Target(target.Parent); err != nil {
			return nil, err
		}
	}
	renderings, err := Render(ctx, tools, config, opts.Repo, "", host)
	if err != nil {
		return nil, err
	}
	rendering := renderings[target.Name]
	index, err := newFileIndex(opts.Repo)
	if err != nil {
		return nil, err
	}
	report := &DryRunReport{Target: target.Name, Notices: rendering.Notices}
	dir, err := os.MkdirTemp("", "repomap-dry-run-*")
	if err != nil {
		return nil, err
	}
	c, err := createCluster(ctx, tools, opts.Repo, target, dir)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	if opts.Keep && c.server == nil {
		logger.Infof("kept cluster %s: docker exec -it %s kubectl --kubeconfig %s get all -A", c.name, c.node, c.kubeconfig)
	} else {
		defer func() { _ = os.RemoveAll(dir) }()
		defer c.delete(ctx)
	}

	version, err := c.version(ctx)
	if err != nil {
		return nil, err
	}
	report.Cluster = c.provider + " " + version

	run := &dryRun{cluster: c, renderings: renderings, config: config, target: target, repo: opts.Repo, report: report, index: index}
	if err := run.prepare(ctx, rendering); err != nil {
		return nil, err
	}
	for _, component := range rendering.Components {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := run.check(ctx, component); err != nil {
			return nil, err
		}
	}
	report.Duration = time.Since(started).Round(time.Second).String()
	if opts.Keep && c.server != nil {
		file, err := c.context(ctx, "")
		if err != nil {
			return nil, err
		}
		logger.Infof("%s keeps running until you press Ctrl-C: KUBECONFIG=%s", c.provider, file)
		<-ctx.Done()
	}
	return report, nil
}

type dryRun struct {
	renderings map[string]*Rendering
	cluster    *cluster
	config     Config
	target     Target
	repo       string
	report     *DryRunReport
	index      *fileIndex
}

// serverSideApply is how kustomize-controller writes. Helm creates instead,
// which accepts some manifests that server-side apply rejects, such as a null
// in a field that is not nullable.
var serverSideApply = []string{"apply", "--server-side", "--force-conflicts"}

func isNamespace(o Object) bool { return o.Kind() == "Namespace" && o.group() == "" }

func isDefinition(o Object) bool {
	return o.Kind() == "CustomResourceDefinition" && o.group() == "apiextensions.k8s.io"
}

// prepare installs what a dry-run cannot simulate: definitions, because custom
// resources are only accepted once they are served, and namespaces, because
// objects are only accepted in one that exists.
func (d *dryRun) prepare(ctx context.Context, rendering *Rendering) error {
	used := map[string]bool{}
	for _, component := range rendering.Components {
		for _, object := range component.Objects {
			used[object.group()+"/"+object.Kind()] = true
		}
	}
	extra := &Component{ID: "flux.targets.crds"}
	for _, source := range d.target.CRDs {
		objects, err := d.definitions(ctx, source)
		if err != nil {
			return fmt.Errorf("definitions from %s: %w", source, err)
		}
		// A bundle can hold hundreds of definitions this target never uses.
		for _, object := range objects {
			if isDefinition(object) && used[object.str("spec", "group")+"/"+object.str("spec", "names", "kind")] {
				extra.Objects = append(extra.Objects, object)
			}
		}
	}
	namespaces := slices.Clone(d.target.Namespaces)
	installed, declared := map[string]bool{}, map[string]bool{}
	for _, component := range append([]*Component{extra}, rendering.Components...) {
		if component.Namespace != "" && strings.HasPrefix(component.ID, "HelmRelease/") {
			namespaces = append(namespaces, component.Namespace)
		}
		var definitions, spaces []Object
		for _, object := range component.Objects {
			switch {
			case isNamespace(object):
				declared[object.Name()] = true
				spaces = append(spaces, object)
			case isDefinition(object) && !installed[object.Name()]:
				installed[object.Name()] = true
				definitions = append(definitions, object)
			}
		}
		if err := d.send(ctx, component, definitions, serverSideApply...); err != nil {
			return err
		}
		if err := d.send(ctx, component, spaces, append(slices.Clone(serverSideApply), "--validate=strict")...); err != nil {
			return err
		}
	}
	if len(installed) > 0 {
		if _, err := d.cluster.kubectl(ctx, "", "", "wait", "--for=condition=Established", "crd", "--all", "--timeout=120s"); err != nil {
			return fmt.Errorf("wait for definitions: %w", err)
		}
	}
	slices.Sort(namespaces)
	undeclared := &Component{ID: "Namespaces"}
	for _, namespace := range slices.Compact(namespaces) {
		if !declared[namespace] {
			undeclared.Objects = append(undeclared.Objects, Object{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": namespace}})
		}
	}
	return d.send(ctx, undeclared, undeclared.Objects, serverSideApply...)
}

func (d *dryRun) definitions(ctx context.Context, source string) ([]Object, error) {
	switch {
	case strings.HasPrefix(source, "HelmRelease/"):
		for _, rendering := range d.renderings {
			for _, component := range rendering.Components {
				if component.ID == source && component.Error == "" && component.Skipped == "" {
					return component.Objects, nil
				}
			}
		}
		return nil, errors.New("no rendered target has this release")
	case !strings.Contains(source, "://"):
		data, err := os.ReadFile(filepath.Join(d.repo, source))
		if err != nil {
			return nil, err
		}
		return ParseObjects(string(data))
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New(response.Status)
	}
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	return ParseObjects(string(data))
}

// unreachable is kubectl failing to talk to the cluster, which says nothing
// about the object it was sending.
var unreachable = regexp.MustCompile(`connection refused|connection reset|i/o timeout|TLS handshake timeout|Unable to connect to the server|the server is currently unable|Error response from daemon|is not running|Cannot connect to the Docker daemon`)

// rejection separates what the cluster said about an object, returned as a
// message, from kubectl not being able to ask, returned as an error.
func rejection(ctx context.Context, err error) (string, error) {
	var failed *toolError
	switch {
	case err == nil:
		return "", nil
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.As(err, &failed) && failed.Stderr != "" && !unreachable.MatchString(failed.Stderr):
		return failed.Stderr, nil
	}
	return "", err
}

// send runs a kubectl command on objects in one request and attributes any rejection to the
// objects that caused it.
func (d *dryRun) send(ctx context.Context, component *Component, objects []Object, args ...string) error {
	rejected, err := bisect(objects, func(objects []Object) (string, error) {
		data, err := MarshalObjects(objects)
		if err != nil {
			return "", err
		}
		_, err = d.cluster.kubectl(ctx, component.Namespace, string(data), append(args, "--filename", "-")...)
		return rejection(ctx, err)
	})
	for _, r := range rejected {
		d.fail(component, r.object, r.message)
	}
	return err
}

type rejected struct {
	object  Object // nil when the objects are only rejected together
	message string
}

// bisect finds the objects send rejects by halving a rejected batch, so a few
// bad objects in a large component cost a few requests.
func bisect(objects []Object, send func([]Object) (string, error)) ([]rejected, error) {
	if len(objects) == 0 {
		return nil, nil
	}
	message, err := send(objects)
	if err != nil || message == "" {
		return nil, err
	}
	if len(objects) == 1 {
		return []rejected{{objects[0], message}}, nil
	}
	half := len(objects) / 2
	found, err := bisect(objects[:half], send)
	if err != nil {
		return found, err
	}
	second, err := bisect(objects[half:], send)
	found = append(found, second...)
	if err == nil && len(found) == 0 {
		found = []rejected{{nil, message}}
	}
	return found, err
}

func (d *dryRun) check(ctx context.Context, component *Component) error {
	d.report.Components++
	if component.Skipped != "" {
		d.report.Skipped = append(d.report.Skipped, SkippedItem{ID: component.ID, Reason: component.Skipped})
	}
	if component.Changed != "" {
		d.report.Notices = append(d.report.Notices, component.ID+" is rendered with changed values: "+component.Changed)
	}
	if component.Error != "" {
		d.fail(component, nil, component.Error)
	}
	var objects []Object
	for _, object := range component.Objects {
		if exception := d.config.exception(d.target.Name, object.ID()); exception != nil && !strings.HasSuffix(object.group(), ".toolkit.fluxcd.io") {
			d.report.Skipped = append(d.report.Skipped, SkippedItem{ID: object.ID(), Reason: exception.Reason})
			continue
		}
		d.report.Objects++
		if !isDefinition(object) && !isNamespace(object) {
			objects = append(objects, object)
		}
	}
	dryRun := []string{"--dry-run=server", "--validate=strict"}
	if strings.HasPrefix(component.ID, "HelmRelease/") {
		return d.send(ctx, component, objects, append([]string{"create"}, dryRun...)...)
	}
	return d.send(ctx, component, objects, append(slices.Clone(serverSideApply), dryRun...)...)
}

func (d *dryRun) fail(component *Component, object Object, message string) {
	failure := Failure{Component: component.ID, Message: message}
	id := component.ID
	if object != nil {
		failure.Object = object.ID()
		if !strings.HasPrefix(component.ID, "HelmRelease/") {
			id = object.ID()
		}
	}
	failure.File, failure.Line = d.index.locate(id, component.Source)
	d.report.Failures = append(d.report.Failures, failure)
}

// Err returns an error when anything was rejected.
func (r *DryRunReport) Err() error {
	if len(r.Failures) == 0 {
		return nil
	}
	return fmt.Errorf("%s: %d of %d objects in %d components failed the dry-run", r.Target, len(r.Failures), r.Objects, r.Components)
}
