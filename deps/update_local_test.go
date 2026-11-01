package deps

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	localTestUI       = "@acme/ui"
	localTestUIVer    = "0.3.0"
	localTestUILatest = "0.4.0"
	localTestLib      = "github.com/acme/lib"
	localTestLibPin   = "v1.2.0"
)

// localLinkFixture lays out an app whose pnpm manifest links @acme/ui and
// whose go.mod requires github.com/acme/lib, with the checkouts under
// <tmp>/src/github.com/acme/{ui/packages/ui,lib} and a go.work above app.
type localLinkFixture struct {
	root, app, src, uiCheckout, libCheckout, goWork string
}

func newLocalLinkFixture(t *testing.T, uiSpec string, goWork bool) localLinkFixture {
	t.Helper()
	root := t.TempDir()
	f := localLinkFixture{
		root:        root,
		app:         filepath.Join(root, "app"),
		src:         filepath.Join(root, "src"),
		uiCheckout:  filepath.Join(root, "src", "github.com", "acme", "ui", "packages", "ui"),
		libCheckout: filepath.Join(root, "src", "github.com", "acme", "lib"),
	}
	writeFile(t, filepath.Join(f.uiCheckout, "package.json"), `{"name": "`+localTestUI+`", "version": "`+localTestUIVer+`"}`)
	writeFile(t, filepath.Join(f.libCheckout, "go.mod"), "module "+localTestLib+"\n\ngo 1.22\n")
	writeFile(t, filepath.Join(f.app, "package.json"), `{"name": "app", "dependencies": {"`+localTestUI+`": "`+uiSpec+`"}}`)
	writeFile(t, filepath.Join(f.app, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n")
	writeFile(t, filepath.Join(f.app, "go.mod"), "module github.com/acme/app\n\ngo 1.22\n\nrequire "+localTestLib+" "+localTestLibPin+"\n")
	if goWork {
		f.goWork = filepath.Join(root, "go.work")
		writeFile(t, f.goWork, "go 1.22\n\nuse (\n\t./app\n\t./src/github.com/acme/lib\n)\n")
		t.Setenv("GOWORK", f.goWork)
	} else {
		t.Setenv("GOWORK", "off")
	}
	return f
}

func localTestLabels(candidates []UpdateCandidate) []string {
	var out []string
	for _, c := range candidates {
		out = append(out, string(c.Manager)+":"+c.Name+" "+string(c.source())+" "+c.localLabel()+" "+c.discoveryError)
	}
	return out
}

func TestDiscoverUpdateCandidatesMapsLocalSources(t *testing.T) {
	cases := []struct {
		name   string
		uiSpec string
		goWork bool
		goMod  string
		extra  map[string]string
		want   []string
	}{
		{
			name:   "pnpm link and go.work use",
			uiSpec: "link:../src/github.com/acme/ui/packages/ui",
			goWork: true,
			want: []string{
				"go:" + localTestLib + " local go.work ./src/github.com/acme/lib ",
				"pnpm:" + localTestUI + " local link:../src/github.com/acme/ui/packages/ui ",
			},
		},
		{
			name:   "go.mod replace without a workspace",
			uiSpec: "^" + localTestUIVer,
			goMod:  "module github.com/acme/app\n\ngo 1.22\n\nrequire " + localTestLib + " " + localTestLibPin + "\n\nreplace " + localTestLib + " => ../src/github.com/acme/lib\n",
			want: []string{
				"go:" + localTestLib + " local replace => ../src/github.com/acme/lib ",
				"pnpm:" + localTestUI + " remote  ",
			},
		},
		{
			name:   "link to the wrong package is a discovery error",
			uiSpec: "link:../src/github.com/acme/lib",
			extra:  map[string]string{"src/github.com/acme/lib/package.json": `{"name": "@acme/other"}`},
			want: []string{
				"go:" + localTestLib + " remote  ",
				"pnpm:" + localTestUI + " local link:../src/github.com/acme/lib " + localTestUI + `: link:../src/github.com/acme/lib is package "@acme/other", not "` + localTestUI + `"`,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLocalLinkFixture(t, tc.uiSpec, tc.goWork)
			if tc.goMod != "" {
				writeFile(t, filepath.Join(f.app, "go.mod"), tc.goMod)
			}
			for path, content := range tc.extra {
				writeFile(t, filepath.Join(f.root, path), content)
			}
			got, _ := DiscoverUpdateCandidates(f.app, []Manager{ManagerGo, ManagerPNPM}, DiscoverFilter{})
			labels := localTestLabels(got)
			if strings.Join(labels, "\n") != strings.Join(tc.want, "\n") {
				t.Fatalf("candidates:\n%s\nwant:\n%s", strings.Join(labels, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

func localTestRunner() *updateFakeRunner {
	return &updateFakeRunner{responses: map[string]CommandResult{
		"pnpm view " + localTestUI + " versions --json":   {Stdout: `["0.2.0","` + localTestUIVer + `","` + localTestUILatest + `"]`},
		"pnpm view " + localTestUI + " repository --json": {Stdout: `{"type":"git","url":"git+https://github.com/acme/ui.git","directory":"packages/ui"}`},
		"go list -m -versions -json " + localTestLib:      {Stdout: `{"Path":"` + localTestLib + `","Versions":["v1.1.0","` + localTestLibPin + `","v1.3.0"]}`},
	}}
}

// localTestUpdate returns every plan, including those a failing run reports
// through its UpdateError.
func localTestUpdate(t *testing.T, dir string, opts UpdateOptions) []UpdatePlan {
	t.Helper()
	plans, err := updateInTestRepo(context.Background(), dir, opts)
	var failed *UpdateError
	if errors.As(err, &failed) {
		return failed.Plans
	}
	if err != nil {
		t.Fatal(err)
	}
	return plans
}

func localTestPlans(plans []UpdatePlan, root string) []string {
	var out []string
	for _, p := range plans {
		line := strings.Join([]string{string(p.Manager), p.Name, p.OldVersion, "->", p.NewVersion, "local=" + p.Local, "switch=" + p.SwitchTo, "edit=" + strings.Join(p.SourceCommand, " "), "cmd=" + strings.Join(p.Command, " "), "skip=" + p.Skipped, "err=" + p.Error}, " ")
		out = append(out, strings.ReplaceAll(line, root, "<root>"))
	}
	return out
}

func TestUpdateLocalSourceModes(t *testing.T) {
	link := "link:../src/github.com/acme/ui/packages/ui"
	cases := []struct {
		name       string
		uiSpec     string
		goWork     bool
		goWorkFile string
		opts       UpdateOptions
		want       []string
	}{
		{
			name:   "check lists linked rows with the latest release",
			uiSpec: link, goWork: true,
			opts: UpdateOptions{Check: true},
			want: []string{
				"go " + localTestLib + " " + localTestLibPin + " -> v1.3.0 local=go.work ./src/github.com/acme/lib switch= edit= cmd= skip= err=",
				"pnpm " + localTestUI + " " + link + " -> " + localTestUILatest + " local=" + link + " switch= edit= cmd= skip= err=",
			},
		},
		{
			name:   "latest bumps the go pin and leaves the link alone",
			uiSpec: link, goWork: true,
			opts: UpdateOptions{Latest: true, DryRun: true},
			want: []string{
				"go " + localTestLib + " " + localTestLibPin + " -> v1.3.0 local=go.work ./src/github.com/acme/lib switch= edit= cmd=go get " + localTestLib + "@v1.3.0 skip= err=",
				"pnpm " + localTestUI + " " + link + " ->  local=" + link + " switch= edit= cmd= skip=" + localLinkSkipReason + " err=",
			},
		},
		{
			name:   "source remote drops go.work use at the pin and installs the latest release",
			uiSpec: link, goWork: true,
			opts: UpdateOptions{Source: UpdateSourceRemote, DryRun: true},
			want: []string{
				"go " + localTestLib + " " + localTestLibPin + " -> " + localTestLibPin + " local=go.work ./src/github.com/acme/lib switch=remote edit=go work edit -dropuse=./src/github.com/acme/lib cmd=go get " + localTestLib + "@" + localTestLibPin + " skip= err=",
				"pnpm " + localTestUI + " " + link + " -> " + localTestUILatest + " local=" + link + " switch=remote edit= cmd=pnpm add --lockfile-only --ignore-scripts --save-prod " + localTestUI + "@" + localTestUILatest + " skip= err=",
			},
		},
		{
			name:   "source remote with a version applies it to both",
			uiSpec: link, goWork: true,
			opts: UpdateOptions{Source: UpdateSourceRemote, Version: "v1.1.0", DryRun: true, Managers: []Manager{ManagerGo}},
			want: []string{
				"go " + localTestLib + " " + localTestLibPin + " -> v1.1.0 local=go.work ./src/github.com/acme/lib switch=remote edit=go work edit -dropuse=./src/github.com/acme/lib cmd=go get " + localTestLib + "@v1.1.0 skip= err=",
			},
		},
		{
			name:   "source local adds a go.work use and links the checkout",
			uiSpec: "^" + localTestUIVer, goWork: true,
			goWorkFile: "go 1.22\n\nuse ./app\n",
			opts:       UpdateOptions{Source: UpdateSourceLocal, DryRun: true},
			want: []string{
				"go " + localTestLib + " " + localTestLibPin + " ->  local= switch=local go.work ./src/github.com/acme/lib edit=go work edit -use=./src/github.com/acme/lib cmd= skip= err=",
				"pnpm " + localTestUI + " ^" + localTestUIVer + " ->  local= switch=local " + link + " edit= cmd=pnpm add --lockfile-only --ignore-scripts --save-prod " + localTestUI + "@" + link + " skip= err=",
			},
		},
		{
			name:   "source local follows a go.work written with absolute paths",
			uiSpec: "^" + localTestUIVer, goWork: true,
			goWorkFile: "go 1.22\n\nuse (\n\t./app\n\t<root>/src/github.com/acme/other\n)\n",
			opts:       UpdateOptions{Source: UpdateSourceLocal, Check: true, Managers: []Manager{ManagerGo}},
			want: []string{
				"go " + localTestLib + " " + localTestLibPin + " ->  local= switch=local go.work <root>/src/github.com/acme/lib edit= cmd= skip= err=",
			},
		},
		{
			name:   "source local without a workspace writes a go.mod replace",
			uiSpec: "^" + localTestUIVer,
			opts:   UpdateOptions{Source: UpdateSourceLocal, Check: true, Managers: []Manager{ManagerGo}},
			want: []string{
				"go " + localTestLib + " " + localTestLibPin + " ->  local= switch=local replace => ../src/github.com/acme/lib edit= cmd= skip= err=",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLocalLinkFixture(t, tc.uiSpec, tc.goWork)
			if tc.goWorkFile != "" {
				writeFile(t, filepath.Join(f.src, "github.com", "acme", "other", "go.mod"), "module github.com/acme/other\n\ngo 1.22\n")
				writeFile(t, f.goWork, strings.ReplaceAll(tc.goWorkFile, "<root>", f.root))
			}
			opts := tc.opts
			opts.Runner = localTestRunner()
			opts.LocalRoot = f.src
			if opts.Managers == nil {
				opts.Managers = []Manager{ManagerGo, ManagerPNPM}
			}
			got := localTestPlans(localTestUpdate(t, f.app, opts), f.root)
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Fatalf("plans:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

func TestUpdateSourceLocalFailsWithoutCheckout(t *testing.T) {
	f := newLocalLinkFixture(t, "^"+localTestUIVer, false)
	plans := localTestUpdate(t, f.app, UpdateOptions{
		Source: UpdateSourceLocal, Check: true, Managers: []Manager{ManagerGo},
		Runner: localTestRunner(), LocalRoot: filepath.Join(f.root, "elsewhere"),
	})
	want := "go " + localTestLib + " " + localTestLibPin + " ->  local= switch= edit= cmd= skip= err=" + localTestLib + ": no local checkout with module " + localTestLib + " at <root>/elsewhere/github.com/acme/lib"
	if got := strings.Join(localTestPlans(plans, f.root), "\n"); got != want {
		t.Fatalf("plans:\n%s\nwant:\n%s", got, want)
	}
}

// goEditRunner runs `go work edit` / `go mod edit` for real and fakes the rest,
// so a source switch edits the fixture without network access.
type goEditRunner struct{ fake *updateFakeRunner }

func (r goEditRunner) Run(ctx context.Context, cmd Command) (CommandResult, error) {
	if cmd.Name == "go" && len(cmd.Args) > 1 && cmd.Args[1] == "edit" {
		return ExecRunner{}.Run(ctx, cmd)
	}
	return r.fake.Run(ctx, cmd)
}

func TestUpdateGoSourceSwitchRoundTrip(t *testing.T) {
	f := newLocalLinkFixture(t, "^"+localTestUIVer, true)
	runner := goEditRunner{fake: &updateFakeRunner{succeedByDefault: true, responses: localTestRunner().responses}}
	base := UpdateOptions{Managers: []Manager{ManagerGo}, Runner: runner, LocalRoot: f.src}

	toRemote := base
	toRemote.Source = UpdateSourceRemote
	plans, err := updateInTestRepo(context.Background(), f.app, toRemote)
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != 1 || !plans[0].Written || plans[0].Error != "" {
		t.Fatalf("switch to remote: %#v", plans)
	}
	work, err := os.ReadFile(f.goWork)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(work), "acme/lib") {
		t.Fatalf("go.work still uses the checkout:\n%s", work)
	}

	toLocal := base
	toLocal.Source = UpdateSourceLocal
	plans, err = updateInTestRepo(context.Background(), f.app, toLocal)
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != 1 || !plans[0].Written || plans[0].Error != "" {
		t.Fatalf("switch to local: %#v", plans)
	}
	got, err := DiscoverUpdateCandidates(f.app, []Manager{ManagerGo}, DiscoverFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if labels := strings.Join(localTestLabels(got), "\n"); labels != "go:"+localTestLib+" local go.work ./src/github.com/acme/lib " {
		t.Fatalf("after round trip: %s", labels)
	}
}

func TestUpdateSourceSwitchFailsWhenTheEditDidNotTake(t *testing.T) {
	f := newLocalLinkFixture(t, "^"+localTestUIVer, true)
	runner := &updateFakeRunner{succeedByDefault: true, responses: localTestRunner().responses}
	plans := localTestUpdate(t, f.app, UpdateOptions{Source: UpdateSourceRemote, Managers: []Manager{ManagerGo}, Runner: runner})
	want := localTestLib + " still resolves locally from go.work ./src/github.com/acme/lib"
	if len(plans) != 1 || plans[0].Error != want {
		t.Fatalf("plans = %#v, want error %q", plans, want)
	}
}

func TestEnvOverrideIsReportedButNotSwitchable(t *testing.T) {
	t.Setenv("FACET_PACKAGE_PATH", "/checkouts/facet")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "package.json"), `{"name": "app", "dependencies": {"@flanksource/facet": "0.1.73"}}`)
	writeFile(t, filepath.Join(dir, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n")
	got, err := DiscoverUpdateCandidates(dir, []Manager{ManagerPNPM}, DiscoverFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if labels := strings.Join(localTestLabels(got), "\n"); labels != "pnpm:@flanksource/facet local $FACET_PACKAGE_PATH=/checkouts/facet " {
		t.Fatalf("candidates = %s", labels)
	}
	plans := localTestUpdate(t, dir, UpdateOptions{Check: true, Managers: []Manager{ManagerPNPM}, Runner: &updateFakeRunner{responses: map[string]CommandResult{
		"pnpm view @flanksource/facet versions --json": {Stdout: `["0.1.72","0.1.73"]`},
	}}})
	if got := strings.Join(localTestPlans(plans, dir), "\n"); got != "pnpm @flanksource/facet 0.1.73 ->  local=$FACET_PACKAGE_PATH=/checkouts/facet switch= edit= cmd= skip=already up to date err=" {
		t.Fatalf("check plans = %s", got)
	}
	if switchable := filterSourceSwitchCandidates(got, UpdateSourceRemote); len(switchable) != 0 {
		t.Fatalf("env override must not switch to remote: %#v", switchable)
	}

	m := newUpdateChoiceTreeModel([]UpdateChoice{{Candidate: got[0]}})
	m.moveCursorTo(localTestTreeLeaf(t, m, "@flanksource/facet"))
	m = updateTreeTestKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")})
	if want := "@flanksource/facet resolves through $FACET_PACKAGE_PATH; unset it to use the published package"; m.message != want {
		t.Fatalf("message = %q, want %q", m.message, want)
	}
}

func localTestTreeLeaf(t *testing.T, m updateChoiceTreeModel, name string) *updateChoiceTreeNode {
	t.Helper()
	for _, n := range m.visible {
		if !n.IsDir && n.Name == name {
			return n
		}
	}
	t.Fatalf("no leaf %s", name)
	return nil
}

func TestUpdateChoiceTreeTogglesLinkedPackageToRemote(t *testing.T) {
	link := &localSource{Kind: localSourceNPMLink, Spec: "link:../ui"}
	m := newUpdateChoiceTreeModel([]UpdateChoice{
		{Candidate: UpdateCandidate{Manager: ManagerPNPM, Name: localTestUI, Current: "link:../ui", Scope: "dependencies", File: "package.json", local: link}, LatestStable: localTestUILatest, Versions: []string{localTestUILatest}},
		{Candidate: UpdateCandidate{Manager: ManagerGo, Name: localTestLib, Current: localTestLibPin, Scope: "require", File: "go.mod", local: &localSource{Kind: localSourceGoWorkUse, Spec: "../lib"}}, LatestStable: "v1.3.0", Versions: []string{"v1.3.0"}},
	})

	m = updateTreeTestKey(m, tea.KeyMsg{Type: tea.KeyCtrlA})
	if got := localTestSelections(m); got != localTestLib+" @v1.3.0 ,"+localTestUI+" @ " {
		t.Fatalf("ctrl+a must not unlink the package: %s", got)
	}

	for _, name := range []string{localTestUI, localTestLib} {
		m.moveCursorTo(localTestTreeLeaf(t, m, name))
		m = updateTreeTestKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")})
	}
	if got := localTestSelections(m); got != localTestLib+" @"+localTestLibPin+" remote,"+localTestUI+" @"+localTestUILatest+" remote" {
		t.Fatalf("after o: %s", got)
	}

	m.moveCursorTo(localTestTreeLeaf(t, m, localTestUI))
	m = updateTreeTestKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")})
	if got := localTestSelections(m); got != localTestLib+" @"+localTestLibPin+" remote" {
		t.Fatalf("second o keeps the link and deselects it: %s", got)
	}
}

func TestUpdateChoiceTreeRequestsCheckoutForRemoteRow(t *testing.T) {
	m := newUpdateChoiceTreeModel([]UpdateChoice{
		{Candidate: UpdateCandidate{Manager: ManagerGo, Name: localTestLib, Current: localTestLibPin, Scope: "require", File: "go.mod"}, LatestStable: "v1.3.0"},
	})
	m.moveCursorTo(localTestTreeLeaf(t, m, localTestLib))
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")})
	m = next.(updateChoiceTreeModel)
	if m.pendingLocal == nil || m.pendingLocal.Name != localTestLib || cmd == nil {
		t.Fatalf("o on a remote row must quit to discover its checkout: pending=%v", m.pendingLocal)
	}
}

func localTestSelections(m updateChoiceTreeModel) string {
	var out []string
	for _, s := range m.selections() {
		out = append(out, s.Candidate.Name+" @"+s.Version+" "+string(s.Source))
	}
	return strings.Join(out, ",")
}

func TestParseNPMRepository(t *testing.T) {
	cases := map[string]string{
		`{"type":"git","url":"git+https://github.com/flanksource/clicky-ui.git","directory":"packages/ui"}`: "github.com/flanksource/clicky-ui packages/ui",
		`{"url":"git@github.com:flanksource/facet.git"}`:                                                    "github.com/flanksource/facet ",
		`"github:flanksource/icons"`:                                                                        "github.com/flanksource/icons ",
		`"flanksource/gavel"`:                                                                               "github.com/flanksource/gavel ",
		`{"url":"https://gitlab.com/acme/ui#main"}`:                                                         "gitlab.com/acme/ui ",
	}
	for stdout, want := range cases {
		repo, dir, err := parseNPMRepository(stdout)
		if err != nil {
			t.Fatalf("%s: %v", stdout, err)
		}
		if got := repo + " " + dir; got != want {
			t.Fatalf("%s = %q, want %q", stdout, got, want)
		}
	}
	if _, _, err := parseNPMRepository(""); err == nil {
		t.Fatal("empty repository must fail")
	}
}
