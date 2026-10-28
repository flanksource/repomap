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

### `deps update`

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

The `actions` manager scans `.github/workflows/*.yml|yaml` and composite `action.yml|yaml` files. It finds external step actions and reusable workflow jobs. Local actions, Docker actions, branch refs, and references without a version are reported as skipped. `--latest` selects the highest stable full release tag, such as `v5.0.1`; `--version` accepts an advertised tag. Existing full-SHA pins stay pinned to the selected tag's commit, and recognized version comments are updated. A SHA pin that cannot be matched to an advertised version tag fails `--check` and `--latest` with a per-reference error. Git's configured credentials are used for private repositories.

pnpm workspace members share their owning workspace lockfile. Default and named catalog references are resolved before comparing versions, and catalog updates preserve the references in package manifests. Previews identify the catalog file and affected consumers. Selecting a catalog update affects every consumer of that entry, including consumers outside a file filter. Selecting different versions for the same catalog entry fails before writing.

Updates run package managers in lockfile-only mode with lifecycle scripts disabled. They do not install `node_modules`, build bundles, or run application tests. Root-package updates use pnpm's workspace-root flag, and overlapping workspaces update serially before their lockfiles are refreshed.

Applied updates automatically stage only the updater's changes, including changed catalog and lockfiles. Existing staged and unstaged edits remain separate, including edits in the same tracked file. Applying updates requires a Git repository; unmerged targets and pre-existing untracked target files are rejected before writing. Newly generated lockfiles can be staged normally. Temporary staging artifacts live under `.tmp/`.

Lookup, update, lockfile, and staging failures return a nonzero exit status with per-dependency results and command diagnostics. A shared failure is printed once on stderr; affected table rows refer to its number, such as `failed [1]`. JSON retains the full per-dependency `error` and `stage_error` fields. Failed mutating commands are not retried. If an update fails, its repository is not staged; inspect the reported changed files before rerunning. If staging conflicts with existing edits or the index changes concurrently, the real index is preserved and written files remain available for review with `git diff` and `git diff --cached`. Resolve overlapping edits and select the intended hunks deliberately with `git add -p -- <path>`; rerunning the updater does not stage changes already at the selected version. Repomap does not commit, push, reset, or stash changes.

If an update is blocked by an unmerged target, removing conflict markers alone does not mark it resolved in Git. Review the resolution, then run `git add -- <path>` from the reported repository. Run `git diff --name-only --diff-filter=U` to check for remaining unmerged files. Once it prints no paths, rerun your original update command, for example `repomap deps update --filter '*flanksource*' --latest`.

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
