---
cwd: ..
timeout: 5m
---

| Name | CWD | Command | Exit Code | CEL Validation |
|------|-----|---------|-----------|----------------|
| Clicky task lifecycle and slot race tests | ../../clicky | env GOWORK=off go test -race ./task | 0 | stdout.contains("ok") |
| Security and completion race tests | | go test -race ./deps -run '^TestUpdateRegressions$' -count=1 | 0 | stdout.contains("ok") |
| Dependency and CLI regressions | | go test ./deps/... ./imageupdate ./cmd/repomap | 0 | stdout.contains("ok") |
| Build CLI | | make build | 0 | exitCode == 0 |
| Single-slot JSON failure preserves stderr progress | | env -u GITHUB_TOKEN -u GH_TOKEN .bin/repomap deps update --security --manager go --filter github.com/flanksource/clicky --check --max-concurrent=1 --json | 1 | size(json) > 0 && json[0].error.contains("GITHUB_TOKEN") && stderr.contains("Security updates") && !stdout.contains("Discovering security dependencies") |
