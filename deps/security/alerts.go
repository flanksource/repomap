package security

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
)

type Package struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
}

type Vulnerability struct {
	Package  Package `json:"package"`
	Range    string  `json:"vulnerable_version_range"`
	Severity string  `json:"severity"`
}

type Alert struct {
	Number     int    `json:"number"`
	State      string `json:"state"`
	URL        string `json:"html_url"`
	Dependency struct {
		Package  Package `json:"package"`
		Manifest string  `json:"manifest_path"`
	} `json:"dependency"`
	Advisory struct {
		GHSA            string          `json:"ghsa_id"`
		CVE             string          `json:"cve_id"`
		Summary         string          `json:"summary"`
		Severity        string          `json:"severity"`
		Withdrawn       *string         `json:"withdrawn_at"`
		Vulnerabilities []Vulnerability `json:"vulnerabilities"`
	} `json:"security_advisory"`
	Vulnerability Vulnerability `json:"security_vulnerability"`
}

type Source interface {
	Alerts(context.Context, string) ([]Alert, error)
}

func (a Alert) Affected(version string) (bool, error) {
	v, err := semver.StrictNewVersion(strings.TrimPrefix(version, "v"))
	if err != nil {
		return false, fmt.Errorf("%s: invalid resolved version %q: %w", a.Dependency.Package.Name, version, err)
	}
	var ranges []Vulnerability
	ranges = append(ranges, a.Advisory.Vulnerabilities...)
	ranges = append(ranges, a.Vulnerability)
	found, affected := false, false
	for _, item := range ranges {
		if item.Package != a.Dependency.Package {
			continue
		}
		if item.Range == "" {
			return false, fmt.Errorf("alert %d: missing affected range", a.Number)
		}
		matches, err := affectedRange(v, item.Range)
		if err != nil {
			return false, fmt.Errorf("alert %d: invalid affected range %q: %w", a.Number, item.Range, err)
		}
		found = true
		if matches {
			affected = true
		}
	}
	if !found {
		return false, fmt.Errorf("alert %d: missing package vulnerability", a.Number)
	}
	return affected, nil
}

var comparatorPattern = regexp.MustCompile(`^(<=|>=|<|>|=)?\s*(v?\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?)$`)

func affectedRange(version *semver.Version, expression string) (bool, error) {
	matched := false
	for _, alternative := range strings.Split(expression, "||") {
		all := true
		for _, part := range strings.Split(alternative, ",") {
			match := comparatorPattern.FindStringSubmatch(strings.TrimSpace(part))
			if match == nil {
				return false, fmt.Errorf("unsupported comparator %q", part)
			}
			bound, err := semver.StrictNewVersion(strings.TrimPrefix(match[2], "v"))
			if err != nil {
				return false, err
			}
			comparison := version.Compare(bound)
			var valid bool
			switch match[1] {
			case "", "=":
				valid = comparison == 0
			case "<":
				valid = comparison < 0
			case "<=":
				valid = comparison <= 0
			case ">":
				valid = comparison > 0
			case ">=":
				valid = comparison >= 0
			}
			all = all && valid
		}
		matched = matched || all
	}
	return matched, nil
}

func Validate(version string, alerts []Alert) error {
	for _, alert := range alerts {
		affected, err := alert.Affected(version)
		if err != nil {
			return err
		}
		if affected {
			return fmt.Errorf("%s@%s is affected by %s (%s)", alert.Dependency.Package.Name, version, alert.Advisory.GHSA, alert.URL)
		}
	}
	return nil
}
