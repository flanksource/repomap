package deps

import (
	"context"
	"path/filepath"
	"testing"
)

// gavel@v0.0.55 requiring an untagged captain commit newer than captain's latest
// tag made `go get captain@v0.0.69 gavel@v0.0.55` fail; --latest must lift the
// required module to what its sibling selection needs.
func TestUpdateLatestRaisesGoModuleToSiblingRequirement(t *testing.T) {
	const (
		toolLatestTag = "v1.6.0"
		toolPseudo    = "v1.6.1-0.20261014132911-cc3d9c2d4798"
	)
	dir := t.TempDir()
	cache := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), `module example.com/app

go 1.22

require (
	github.com/acme/lib v1.0.0
	github.com/acme/tool v1.5.0
)
`)
	libMod := filepath.Join(cache, "lib-v1.1.0.mod")
	writeFile(t, libMod, "module github.com/acme/lib\n\ngo 1.22\n\nrequire github.com/acme/tool "+toolPseudo+"\n")
	toolMod := filepath.Join(cache, "tool-pseudo.mod")
	writeFile(t, toolMod, "module github.com/acme/tool\n\ngo 1.22\n")

	runner := &updateFakeRunner{
		succeedByDefault: true,
		responses: map[string]CommandResult{
			"go list -m -versions -json github.com/acme/lib":           {Stdout: `{"Versions":["v1.0.0","v1.1.0"]}`},
			"go list -m -versions -json github.com/acme/tool":          {Stdout: `{"Versions":["v1.5.0","` + toolLatestTag + `"]}`},
			"go mod download -json github.com/acme/lib@v1.1.0":         {Stdout: `{"GoMod":"` + libMod + `"}`},
			"go mod download -json github.com/acme/tool@" + toolPseudo: {Stdout: `{"GoMod":"` + toolMod + `"}`},
		},
	}
	plans, err := updateInTestRepo(context.Background(), dir, UpdateOptions{Managers: []Manager{ManagerGo}, Runner: runner, Latest: true})
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{"github.com/acme/lib": "v1.1.0", "github.com/acme/tool": toolPseudo}
	for name, version := range want {
		plan := findPlan(plans, name)
		if plan == nil || plan.NewVersion != version || !plan.Written || plan.Error != "" {
			t.Fatalf("%s plan = %#v, want written at %s", name, plan, version)
		}
	}
	wantGet := "go get github.com/acme/lib@v1.1.0 github.com/acme/tool@" + toolPseudo
	for _, cmd := range runner.commands {
		if cmd.Name == "go" && cmd.Args[0] == "get" && cmd.String() != wantGet {
			t.Fatalf("go get = %q, want %q", cmd.String(), wantGet)
		}
	}
}

func TestUpdateLatestFailsGoBatchWhenRequirementsCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), `module example.com/app

go 1.22

require (
	github.com/acme/lib v1.0.0
	github.com/acme/tool v1.5.0
)
`)
	runner := &updateFakeRunner{
		succeedByDefault: true,
		responses: map[string]CommandResult{
			"go list -m -versions -json github.com/acme/lib":  {Stdout: `{"Versions":["v1.0.0","v1.1.0"]}`},
			"go list -m -versions -json github.com/acme/tool": {Stdout: `{"Versions":["v1.5.0","v1.6.0"]}`},
			"go mod download -json github.com/acme/lib@v1.1.0": {Stdout: `{"Error":"proxy unreachable"}`},
		},
	}
	plans, err := updateInTestRepo(context.Background(), dir, UpdateOptions{Managers: []Manager{ManagerGo}, Runner: runner, Latest: true})
	if err == nil {
		t.Fatal("expected update error")
	}
	for _, name := range []string{"github.com/acme/lib", "github.com/acme/tool"} {
		plan := findPlan(plans, name)
		if plan == nil || plan.Written || plan.Error == "" {
			t.Fatalf("%s plan = %#v, want failed unwritten", name, plan)
		}
	}
	for _, cmd := range runner.commands {
		if cmd.Name == "go" && cmd.Args[0] == "get" {
			t.Fatalf("go get ran despite unreadable requirements: %q", cmd.String())
		}
	}
}
