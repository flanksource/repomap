package deps

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/flanksource/repomap/deps/security"
	"golang.org/x/mod/module"
)

func validateSecurityGoVersion(ctx context.Context, candidate UpdateCandidate, opts UpdateOptions) error {
	if !module.IsPseudoVersion(opts.Version) {
		return fmt.Errorf("%q is not a canonical Go pseudo-version", opts.Version)
	}
	if err := security.Validate(opts.Version, candidate.Security); err != nil {
		return err
	}
	command := Command{Dir: candidate.Dir, Name: "go", Args: []string{"list", "-m", "-json", candidate.Name + "@" + opts.Version}, Env: []string{"GOWORK=off", "GOFLAGS=-mod=readonly"}}
	result, err := opts.Runner.Run(ctx, command)
	if err != nil {
		return fmt.Errorf("verify Go security target: %s", commandFailure(command, result, err))
	}
	var resolved struct{ Path, Version string }
	if err := json.Unmarshal([]byte(result.Stdout), &resolved); err != nil {
		return err
	}
	if resolved.Path != candidate.Name || resolved.Version != opts.Version {
		return fmt.Errorf("resolved Go module %s@%s instead of %s@%s", resolved.Path, resolved.Version, candidate.Name, opts.Version)
	}
	return nil
}
