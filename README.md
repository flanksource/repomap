# repomap

A repository structure analysis tool that classifies files by language, scope, and technology. It parses Kubernetes YAML manifests, analyzes git commits, detects version changes, and evaluates configurable severity rules using CEL expressions.

## Install

```bash
go install github.com/flanksource/repomap/cmd/repomap@latest
```

Or build from source:

```bash
make build    # outputs to .bin/repomap
make install  # installs to $GOPATH/bin
```

## Quick Start

```bash
# Scan current directory
repomap

# Scan a specific path
repomap scan ./my-repo

# Show all files including unclassified
repomap scan --all

# Flat table output
repomap scan --flat
```

## Commands

### `scan` (default)

Scan a repository and classify tracked files by language, scope, and Kubernetes references.

```bash
repomap scan [path]
```

| Flag | Description | Default |
|------|-------------|---------|
| `--commit` | Git commit to scan at | `HEAD` |
| `--all` | Show all files including those with no scopes | `false` |
| `--flat` | Output flat table instead of tree | `false` |
| `--cwd` | Override working directory | `.` |

When run without a subcommand, `repomap` defaults to `scan`.

### `config`

Display the merged configuration (user `repomap.yaml` + embedded defaults).

```bash
repomap config [--path ./my-repo]
```

### `eval`

Evaluate CEL expressions against a sample context for testing severity rules.

```bash
# Test an inline expression
repomap eval --expr 'change.type == "deleted"'

# Evaluate rules from a YAML file
repomap eval --file rules.yaml

# Test Kubernetes-specific rules
repomap eval --expr 'kubernetes.kind == "Secret"'
```

### `deps`

Generate dependency graphs for Go, Maven, Gradle, npm, pnpm, and GitHub Actions projects.

```bash
# Pretty tree output
repomap deps

# JSON export via stdout
repomap deps --json > out.json

# Only scan selected managers
repomap deps --manager go,pnpm

# Include transitive dependencies
repomap deps --depth 0
```

By default, `deps` auto-detects supported manifests and reads local manifest or
lockfile content without running package-manager commands. It prints direct
dependencies by default; use `--depth 0` for the full graph available from the
local files.

Use `--sources` to look up where each Go, npm, pnpm, image and Helm dependency comes from. It adds a `repository` to each one, over the network, and works at any depth. An image or chart is matched to the repository of the same name when that repository holds a Dockerfile, or that chart, because an image often keeps the source label of its base image. Transitive npm and pnpm packages are not looked up. A dependency with no known repository has an empty `repository`; one whose lookup failed has a `repository_error` as well.

### `deps update`

Use `repomap deps update --security --check` to list updates for open GitHub Dependabot alerts. Set `GITHUB_TOKEN` or `GH_TOKEN` with Dependabot alerts read permission. The repository is inferred from `origin`; use `--repo owner/name` to override it. All severities are included, and dismissed or withdrawn alerts are excluded.

Security updates show task progress for discovery, repository alerts, image scans, dependency explanations, version resolution, application, verification, and staging. Supervisors consume no concurrency slots, so `--max-concurrent=1` can run the complete workflow. Independent apply lanes finish before verification and staging, including when another lane fails. Progress is written to stderr; JSON output remains on stdout.

Transitive security findings show their import chains in the terminal and structured `import_chains` in JSON. Go uses `go mod why -m` to show actual package imports; npm/pnpm use the local lockfile graph. Missing local paths are reported explicitly.

For npm/pnpm, chains include only vulnerable versions within the selected workspace packages. pnpm peer variants retain their separate dependency graphs. A safe direct version does not hide a vulnerable nested copy; nested copies remain report-only findings that identify the parent dependency to update.

Add `--recursive` to `deps` or `deps update` to follow the nearest `go.work` and its `use` entries, including sibling modules outside the selected directory. Modules and workspace cycles are deduplicated; missing use paths fail with the workspace file and path. Security mode reads alerts from each module's owning GitHub repository. Omit `--repo` when traversing multiple repositories.

For container images, install [Trivy](https://trivy.dev/) and run `repomap deps update --security --manager image --check` to scan Kubernetes/Flux image references and Dockerfile base images. Use `repomap deps update --security --manager image --update` to apply fixes, or add `--dry-run` to preview. `--update` is an alias for `-y`. Dockerfile literal references and global ARG defaults are updated while preserving stages and expressions. A shared ARG controlling different image identities is rejected rather than silently modifying unscanned images.

Image updates target the newest compatible published tag, keeping the current tag suffix (such as `-alpine`). Trivy scans both the current and target images. A target must remove at least one detected vulnerability and introduce none; remaining vulnerabilities are included in the results. Applied references retain the target tag and pin the exact scanned digest. Image-only security updates do not require a GitHub token. Scanner or registry failures return nonzero; tags with no available fix are reported for manual remediation.

Image scans use Trivy's default platform; the reported findings describe that platform.

Dockerfile bases supplied through ARGs without usable global defaults remain visible as `not scanned` findings, with the expression, file, and line. Other bases and dependency types continue. Repomap does not guess build-time values or edit unresolved references.

Registry tag/index, digest, and image-label lookups reuse existing `docker login` credentials from `$DOCKER_CONFIG/config.json` or `~/.docker/config.json`, including `credsStore` and per-registry `credHelpers`. Helpers must be on `PATH`. Saved identity tokens retain the registry's token-exchange flow, and bearer tokens remain intact. Configured helper/configuration errors are reported; registries without saved credentials use anonymous access.

Run `repomap deps update --security -y --dry-run --json` to preview commands or `repomap deps update --security -y` to apply the latest safe stable releases. Without `-y`, use the existing selection tree. Direct Go/npm/pnpm dependencies and Go indirect requirements can be updated. Node transitive dependencies, replacements, unsupported ecosystems, and package identity migrations require manual remediation and remain visible in results. Node version ranges require a lockfile to verify the installed version. Targets and resolved results are checked against the advisories before staging; GitHub alerts are read only and may remain open until GitHub scans the updated default branch.

Preview or apply direct dependency updates across package manifests:

```bash
# Resolve available updates without changing files or the Git index
repomap deps update '@flanksource/clicky-ui' ../gavel --check

# Preview the highest stable version and its package-manager commands
repomap deps update '@flanksource/clicky-ui' ../gavel --latest --dry-run --json

# Apply a selected dependency version
repomap deps update '@example/ui' ./web --version 2.0.0

# Preview external action and reusable workflow updates
repomap deps update --manager actions --check .github/workflows

# Preview the newest stable exact release tags without writing
repomap deps update --manager actions --latest --dry-run .github/workflows

# Show every dependency in the picker, including those already up to date
repomap deps update -i ./web

# Open the picker, press v on a Go module or Git sourced npm/pnpm dependency,
# choose Git commit (SHA), then choose a remote branch or PR head and a commit
repomap deps update 'github.com/flanksource/clicky' ./service
```

The SHA picker lists remote branches and the 30 newest advertised GitHub pull request or GitLab merge request heads by tip commit date, then shows up to 30 recent commits from the selected ref. It pins the full commit SHA. Go writes the toolchain's canonical module version for that commit; npm and pnpm retain the declared Git source with `#<sha>`. pnpm catalog references and comments remain intact. `--check` and `--latest` skip Git sourced npm/pnpm dependencies with a reason, and `--version` rejects them so a registry version cannot replace a Git source.

To pin without the picker, append `#<ref>` to the dependency pattern. `#<number>` is a GitHub pull request or GitLab merge request head, a full 40-character SHA is used as-is, and anything else is a branch or tag. The ref is resolved with `git ls-remote` against each dependency's repository: the Go module origin, the declared Git source, or the registry `repository` field for published npm/pnpm packages. The full SHA is pinned, so a registry dependency switches to a Git source; a monorepo package keeps its directory as pnpm `&path:<dir>` (npm cannot install a Git subdirectory and is refused). A pull request number or SHA must match dependencies from a single repository.

```bash
# @flanksource/clicky-ui -> github:flanksource/clicky-ui#<sha>&path:packages/ui
repomap deps update '@flanksource/clicky-ui#126' --dry-run

# go get github.com/flanksource/clicky@<sha of main>
repomap deps update 'github.com/flanksource/clicky#main'
```

#### Local checkouts

Dependencies resolved from a local checkout are listed with a `Local` column instead of being dropped: npm/pnpm `link:`, `file:`, `portal:` and path specs, Go modules provided by a `go.work` `use` entry, and local `replace` directives in `go.work` or `go.mod`. A link whose target is missing or holds a different package fails that dependency. Packages a tool swaps through the environment are reported too (today `@flanksource/facet` under `FACET_PACKAGE_PATH`); repomap cannot change your environment, so unset the variable to use the published release.

```bash
# List linked dependencies with their latest release
repomap deps update --filter 'source:local' --check

# Switch linked packages to their latest release and drop go.work use/replace,
# keeping each Go require pin (add --latest to also bump it, or --version)
repomap deps update '*flanksource*' --source remote --dry-run

# Point published dependencies at checkouts under $(go env GOPATH)/src
repomap deps update 'github.com/flanksource/*' --source local --check
repomap deps update '@flanksource/clicky-ui' --source local --local-root ~/code
```

`--source local` finds a Go module at `<root>/<module path>` (dropping a `/vN` suffix when needed) and an npm package from its registry `repository` URL and `directory`, verifying the module path or package name. With a `go.work` present it adds a `use` entry in the style of the file's existing entries, otherwise a `go.mod` replace; npm writes `file:` and pnpm `link:`. In the picker, `o` toggles a row between local and remote. A linked package is never switched by `--latest`, `--version`, `-y` or `ctrl+a` alone. Every switch is re-read after it runs and fails if the dependency still resolves from the old source. `go.work` edits are reported but never staged.

The `actions` manager scans `.github/workflows/*.yml|yaml` and composite `action.yml|yaml` files. It finds external step actions and reusable workflow jobs. Local actions, Docker actions, branch refs, and references without a version are reported as skipped. `--latest` selects the highest stable full release tag, such as `v5.0.1`; `--version` accepts an advertised tag. Existing full-SHA pins stay pinned to the selected tag's commit, and recognized version comments are updated. A SHA pin that cannot be matched to an advertised version tag fails `--check` and `--latest` with a per-reference error. Git's configured credentials are used for private repositories.

pnpm workspace members share their owning workspace lockfile. Default and named catalog references are resolved before comparing versions, and catalog updates preserve the references in package manifests. Previews identify the catalog file and affected consumers. Selecting a catalog update affects every consumer of that entry, including consumers outside a file filter. Selecting different versions for the same catalog entry fails before writing.

npm workspace members resolve installed versions from the owning root lockfile and update through npm's `--workspace` option. Shared lockfile writes run serially, and local workspace dependencies stay linked. `npm-shrinkwrap.json` takes precedence over `package-lock.json` when present. npm package aliases, including aliases in pnpm catalogs, match advisories and registry lookups by the actual package name while retaining the declared alias when updated. JSON exposes that registry identity as `package_name`; filters accept either name.

npm and pnpm put environment variables into a project's `.npmrc` and send them to the registry it names. Before running either, repomap checks the `.npmrc` files that apply and stops if one would send a variable you have set, such as `GITHUB_TOKEN`, anywhere except npm's registry, GitHub Packages, or a registry in your own `~/.npmrc`. It also stops at project settings that change the proxy, turn off certificate checks or load another npm configuration file. To use a private registry, add its line to your own `~/.npmrc`.

```bash
# Preview security updates for both Node package managers
repomap deps update --security --manager npm,pnpm --check ./web

# Apply security updates in the selected workspace
repomap deps update --security --manager npm,pnpm --update ./web
```

Updates run package managers in lockfile-only mode with lifecycle scripts disabled. They do not install `node_modules`, build bundles, or run application tests. Root-package updates use pnpm's workspace-root flag, and overlapping workspaces update serially before their lockfiles are refreshed.

Applied updates automatically stage only the updater's changes, including changed catalog and lockfiles. Existing staged and unstaged edits remain separate, including edits in the same tracked file. Applying updates requires a Git repository; unmerged targets and pre-existing untracked target files are rejected before writing. Newly generated lockfiles can be staged normally. Temporary staging artifacts live under `.tmp/`.

Discovery, lookup, update, lockfile, and staging failures are reported per affected dependency or source while independent updates continue. GitHub alert failures do not block image scans, and image scan failures do not block package updates. Requests sharing writable manifests, lockfiles, or catalogs stop together after a mutation failure; their changes remain unstaged. Successful independent groups can still update and stage, including within the same repository. The command returns nonzero after completing eligible work if any operation failed. Unresolved Dockerfile ARG findings alone are report-only.

A shared failure is printed once on stderr; affected table rows refer to its number, such as `failed [1]`. JSON retains structured success and failure fields, including `written`, `staged`, `error`, and `stage_error`. Failed mutating commands are not retried. Conflicting staging patches remain unstaged while disjoint patches can publish. A concurrent index change prevents publication in that repository and preserves the real index; written files remain available for review with `git diff` and `git diff --cached`. Resolve overlapping edits and select the intended hunks deliberately with `git add -p -- <path>`; rerunning the updater does not stage changes already at the selected version. Repomap does not commit, push, reset, or stash changes.

Go merge and staging conflicts open a recovery menu, including with `--latest`, `--stable`, and `--version`. Review staged and unstaged diffs, retry after manual resolution, accept reviewed working files, choose an available Git index stage 2/3, or regenerate `go.sum` once `go.mod` is valid. Staging conflicts offer an isolated retry or explicitly staging complete working files, including existing user edits. Replacements and full-file staging require a diff preview and confirmation. Checksum regeneration uses a scratch modfile and previews changes to both files. Skip leaves the conflict unresolved while independent updates finish; abort stops remaining work without rolling back completed changes. Unresolved conflicts return nonzero.

`-y`, `--yes`, and `--update` never prompt or resolve conflicts automatically. Headless runs print recovery guidance. Removing conflict markers alone does not mark a file resolved in Git: review the resolution, run `git add -- <path>` from the reported repository, then check `git diff --name-only --diff-filter=U`. Rerun without `-y`/`--update` to use the recovery menu. `--check` and `--dry-run` never apply resolutions or stage files.

### `cache-warm`

Prime the local package caches for dependencies this machine has not checked out.

```bash
# Download a module and its full transitive closure into GOMODCACHE
repomap cache-warm go github.com/flanksource/clicky@v1.21.14

# Take the current version, compile every package, and prove it works offline
repomap cache-warm go github.com/flanksource/commons --build --verify

# A Go dependency may also be a GitHub slug or a repository URL
repomap cache-warm go flanksource/commons
repomap cache-warm go https://github.com/flanksource/commons

# Warm several npm packages into the pnpm store
repomap cache-warm pnpm react@18.2.0 react-dom@18.2.0
```

For each `name@version` spec, repomap creates a throwaway single-dependency
project in a temporary directory, drives the real package manager to download the
closure into the machine's shared cache, then deletes the project. Nothing in the
working tree is touched; what persists is the warmed cache (`GOMODCACHE`, the pnpm
store, or the npm cache). Omit the version to take whatever the manager considers
current — the concrete resolved version is reported back, including Go
pseudo-versions. A Go dependency can be named as a module path, a GitHub
`owner/repo` slug, or a repository URL; all three are canonicalised to the module
path before the go toolchain sees them.

`--build` goes further than downloading. For Go it compiles every package in the
module so `GOCACHE` holds build artifacts and not just source. For npm and pnpm it
lets dependency lifecycle scripts run so native addons are compiled; it does not
run the package's own build script.

`--verify` proves the result rather than assuming it, replaying the work with the
network disabled (`GOPROXY=off`, or an `--offline` install against a frozen
lockfile), so a cache that could not actually build offline fails loudly.

Supported managers are `go`, `npm`, and `pnpm`. This is aimed at CI images,
sandboxes, and air-gapped builds, where a later build must succeed with no network
access.

### `flux`

Render and check what Flux applies to each cluster. Kustomizations are followed from each target's roots, including those applied to another cluster through `spec.kubeConfig`, and HelmReleases are rendered with their values.

```bash
repomap flux targets                             # what deploys where
repomap flux render --target prod --output out/  # one manifest per component
repomap flux dry-run --target prod               # server-side dry-run on a throwaway cluster
repomap flux diff main..HEAD                     # what Flux would change
repomap flux secrets                             # Secrets committed without SOPS
```

`dry-run` starts a cluster, installs the CRDs and namespaces the objects need, dry-runs the rest with strict validation, and deletes the cluster. It never reads your kubeconfig. A target's `cluster` is one of:

| `cluster` | Runs | Use it |
|---|---|---|
| `kube-apiserver` (default) | The API server and etcd as local processes | For validation, which only the API server does |
| `kind`, `k3d` | A whole cluster in Docker, local or remote | When objects depend on what a distribution or its controllers create |

macOS has `kube-apiserver` builds of `.0` releases only, so a target at v1.33.6 is checked with v1.33.0 there. The report names the version used.

Tools are downloaded at pinned versions on first use. SOPS values are replaced with placeholders, never decrypted, and private sources are fetched without your credentials so that results match CI.

Settings live in `repomap.yaml`:

```yaml
flux:
  source: infrastructure # the GitRepository that is this repository
  targets:
    - name: prod
      roots: [clusters/prod/bootstrap]
      cluster: kube-apiserver # the default; or kind, k3d
      version: v1.34.0
      crds: [https://example.org/crds.yaml] # definitions neither the specs nor a chart install; also a path, or HelmRelease/namespace/name of the parent
    - name: tenant
      parent: prod
      kubeConfig: tenant-kubeconfig # Secret named in spec.kubeConfig
      version: v1.34.0
  exceptions: # listed in every report
    - match: HelmRelease/shop/private-chart # Kind/namespace/name of a component, object or Flux source
      reason: the chart registry is private
    - match: HelmRelease/shop/store
      reason: the chart only creates its Secret when it can reach a cluster
      values: {secret: {create: false}} # still rendered and checked, with these values on top
```

### `version`

Print version, commit hash, build date, and Go version.

### Global Flags

| Flag | Description | Default |
|------|-------------|---------|
| `--format` / `--json` / `--yaml` / `--csv` | Output format: `pretty`, `json`, `yaml`, `csv`, `markdown`, `html` | `pretty` |

## Configuration

Repomap looks for `repomap.yaml` in the current directory, walking up to the git root. If none is found, embedded defaults are used. User rules are merged with defaults. See [`example.repomap.yaml`](example.repomap.yaml) for a comprehensive example.

### Scope Rules

Scope rules classify files into categories. Three rule types are supported:

#### 1. Path rules

Glob patterns matched against file paths (doublestar syntax: `*`, `?`, `**`, `{a,b}`).

```yaml
scopes:
  rules:
    ci:
      - path: "Makefile"
      - path: ".github/workflows/*.yml"
      - path: "*.sh"
    app:
      - path: "cmd/**"
      - path: "pkg/**"
```

#### 2. Resource rules

Match Kubernetes resources found in YAML files by `kind`, `name`, `namespace`, or `apiVersion`. Glob patterns are supported for all fields. When multiple fields are specified, all must match.

```yaml
scopes:
  rules:
    security:
      - kind: "Secret"
      - kind: "Role"
      - kind: "ClusterRole"
      - kind: "NetworkPolicy"

    networking:
      - kind: "Service"
      - kind: "Ingress"

    database:
      - kind: "*SQL*"                        # glob: matches MySQL, PostgreSQL, etc.

    secrets:
      - kind: "Secret"
        namespace: "production"              # combined: only production secrets

    infrastructure:
      - namespace: "kube-system"             # all resources in kube-system
```

#### 3. CEL rules

[CEL](https://github.com/google/cel-go) expressions evaluated per Kubernetes resource. Context variables: `kubernetes.kind`, `kubernetes.name`, `kubernetes.namespace`, `kubernetes.api_version`, `kubernetes.labels`, `kubernetes.annotations`.

```yaml
scopes:
  rules:
    flux:
      - when: 'kubernetes.api_version.startsWith("source.toolkit.fluxcd.io")'
      - when: 'kubernetes.api_version.startsWith("kustomize.toolkit.fluxcd.io")'

    argo:
      - when: 'kubernetes.api_version.startsWith("argoproj.io")'

    canary:
      - when: 'kubernetes.labels.tier == "canary"'
      - when: 'kubernetes.annotations.deployment_strategy == "canary"'
```

Rules can be mixed freely within a scope — path, resource, and CEL rules are all evaluated independently.

### Built-in Scopes

The following scopes are detected by default: `ci`, `dependency`, `docs`, `test`, `kubernetes`, `helm`, `terraform`, `bazel`, `go`, `nodejs`, `python`, `java`, `ruby`, `rust`, `php`, `shell`, `jenkins`, `docker`, `markdown`, `security`, `networking`.

## CEL Expression Context

Severity rules are evaluated as [CEL](https://github.com/google/cel-go) expressions with the following context variables:

### `commit.*`

| Variable | Type | Description |
|----------|------|-------------|
| `commit.hash` | `string` | Commit hash |
| `commit.author` | `string` | Author name |
| `commit.author_email` | `string` | Author email |
| `commit.type` | `string` | Conventional commit type (`feat`, `fix`, `chore`, etc.) |
| `commit.scope` | `string` | Conventional commit scope |
| `commit.line_changes` | `int` | Total lines changed |
| `commit.file_count` | `int` | Number of files changed |
| `commit.resource_count` | `int` | Number of K8s resources affected |

### `change.*`

| Variable | Type | Description |
|----------|------|-------------|
| `change.type` | `string` | `added`, `modified`, `deleted`, `renamed` |
| `change.file` | `string` | File path |
| `change.adds` | `int` | Lines added |
| `change.dels` | `int` | Lines deleted |
| `change.field_count` | `int` | K8s fields changed |

### `kubernetes.*`

| Variable | Type | Description |
|----------|------|-------------|
| `kubernetes.is_kubernetes` | `bool` | Whether the change involves a K8s resource |
| `kubernetes.kind` | `string` | Resource kind (`Deployment`, `Secret`, etc.) |
| `kubernetes.api_version` | `string` | API version |
| `kubernetes.namespace` | `string` | Resource namespace |
| `kubernetes.name` | `string` | Resource name |
| `kubernetes.version_upgrade` | `string` | `major`, `minor`, or `patch` |
| `kubernetes.version_downgrade` | `string` | `major`, `minor`, or `patch` |
| `kubernetes.has_sha_change` | `bool` | SHA digest changed |
| `kubernetes.replica_delta` | `int` | Replica count change |
| `kubernetes.has_env_change` | `bool` | Environment variables changed |
| `kubernetes.has_resource_change` | `bool` | CPU/memory resources changed |

### `file.*`

| Variable | Type | Description |
|----------|------|-------------|
| `file.extension` | `string` | File extension (`.go`, `.yaml`, etc.) |
| `file.directory` | `string` | Parent directory |
| `file.is_test` | `bool` | Whether the file is a test file |
| `file.is_config` | `bool` | Whether the file is a config file |
| `file.tech` | `string` | Detected technology |

## Default Severity Rules

These rules are applied automatically unless overridden:

| Rule | Severity |
|------|----------|
| File deletions | Critical |
| K8s Secrets | Critical |
| >500 line changes | Critical |
| >20 files changed | Critical |
| >25 K8s resources changed | Critical |
| RBAC resources (Role, ClusterRole, ServiceAccount, etc.) | High |
| Network resources (Service, Ingress, NetworkPolicy) | High |
| Version downgrades | High |
| Major version upgrades | High |
| SHA digest changes | High |
| >100 line changes | High |
| >10 files changed | High |
| `.env` file changes | High |
| Replica scaling (>10 or <-5) | High |
| Environment variable changes | Medium |
| CPU/memory resource changes | Medium |
| Config file modifications | Medium |
| PV/PVC changes | Medium |

## Library Usage

Repomap can also be used as a Go library:

```go
import "github.com/flanksource/repomap"

conf, _ := repomap.GetConf(".")
fm, _ := conf.GetFileMap("cmd/main.go", "HEAD")

fmt.Println(fm.Language)  // "go"
fmt.Println(fm.Scopes)    // [go ci]
```

## Security update diagnostics

`repomap deps update --security --check` requires resolved package lockfiles. Missing lockfiles are reported with the owning package manager and directory. Optional npm peers that are not installed do not invalidate the graph; missing required entries remain errors.

Repeated alerts are grouped by manifest, package, version and outcome, retaining advisory IDs and unique dependency chains. Image findings share a report across occurrences of the same scanned reference. Locally removed manifests and packages absent from the resolved graph are distinguished from inspection failures.

Automatic Go security updates select stable releases. To select an advisory-published fixed commit explicitly, pass its full canonical pseudo-version with `--version` and filter to that module. Repomap resolves the exact module/version through Go and checks every applicable advisory before applying it. `--check` and `--dry-run` remain read-only.
