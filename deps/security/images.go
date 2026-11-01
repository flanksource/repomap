package security

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/flanksource/repomap/deps/manifest"
	"github.com/google/go-containerregistry/pkg/name"
)

type ImageVulnerability struct {
	ID        string `json:"VulnerabilityID"`
	Package   string `json:"PkgName"`
	Installed string `json:"InstalledVersion"`
	Fixed     string `json:"FixedVersion"`
	Severity  string `json:"Severity"`
	URL       string `json:"PrimaryURL"`
}
type ImageReport struct {
	Reference       string               `json:"reference"`
	DigestReference string               `json:"digest_reference"`
	Vulnerabilities []ImageVulnerability `json:"vulnerabilities"`
}
type ImageChange struct {
	Before    ImageReport `json:"before"`
	After     ImageReport `json:"after"`
	Fixed     int         `json:"fixed"`
	Remaining int         `json:"remaining"`
}
type ImageScanner interface {
	Scan(context.Context, string) (ImageReport, error)
}

var ErrNoImageFix = errors.New("target image fixes none of the detected vulnerabilities")

type Trivy struct {
	Runner  manifest.CommandRunner
	mu      sync.Mutex
	reports map[string]ImageReport
}

func (t *Trivy) Scan(ctx context.Context, reference string) (ImageReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if report, ok := t.reports[reference]; ok {
		return report, nil
	}
	runner := t.Runner
	if runner == nil {
		runner = manifest.ExecRunner{}
	}
	command := manifest.Command{Name: "trivy", Args: []string{"image", "--scanners", "vuln", "--format", "json", "--quiet", "--image-src", "remote", reference}}
	result, err := runner.Run(ctx, command)
	if err != nil {
		return ImageReport{}, fmt.Errorf("scan image %s with Trivy: %w: %s", reference, err, result.Stderr)
	}
	report, err := parseImageReport(reference, result.Stdout)
	if err != nil {
		return ImageReport{}, err
	}
	if t.reports == nil {
		t.reports = map[string]ImageReport{}
	}
	t.reports[reference] = report
	return report, nil
}

func parseImageReport(reference, payload string) (ImageReport, error) {
	var raw struct {
		SchemaVersion int
		ArtifactType  string
		Metadata      struct{ RepoDigests []string }
		Results       []struct{ Vulnerabilities []ImageVulnerability }
	}
	if err := json.Unmarshal([]byte(payload), &raw); err != nil {
		return ImageReport{}, fmt.Errorf("invalid Trivy report for %s: %w", reference, err)
	}
	if raw.SchemaVersion != 2 || raw.ArtifactType != "container_image" {
		return ImageReport{}, fmt.Errorf("invalid Trivy image report for %s", reference)
	}
	report := ImageReport{Reference: reference}
	ref, err := name.ParseReference(reference)
	if err != nil {
		return report, err
	}
	for _, digest := range raw.Metadata.RepoDigests {
		parsed, err := name.NewDigest(digest)
		if err == nil && parsed.Context().Name() == ref.Context().Name() && strings.Contains(digest, "@sha256:") {
			report.DigestReference = digest
			break
		}
	}
	if report.DigestReference == "" {
		return report, fmt.Errorf("Trivy report for %s has no immutable repository digest", reference)
	}
	for _, result := range raw.Results {
		for _, v := range result.Vulnerabilities {
			if v.ID == "" || v.Package == "" {
				return report, fmt.Errorf("Trivy report contains invalid vulnerability metadata")
			}
			report.Vulnerabilities = append(report.Vulnerabilities, v)
		}
	}
	return report, nil
}

func CompareImages(before, after ImageReport) (ImageChange, error) {
	change := ImageChange{Before: before, After: after, Remaining: len(after.Vulnerabilities)}
	old, current := map[string]bool{}, map[string]bool{}
	for _, v := range before.Vulnerabilities {
		old[v.ID+"\x00"+v.Package] = true
	}
	for _, v := range after.Vulnerabilities {
		key := v.ID + "\x00" + v.Package
		current[key] = true
		if !old[key] {
			return change, fmt.Errorf("target image introduces %s in %s", v.ID, v.Package)
		}
	}
	for key := range old {
		if !current[key] {
			change.Fixed++
		}
	}
	if change.Fixed == 0 {
		return change, ErrNoImageFix
	}
	return change, nil
}
