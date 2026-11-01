---
cwd: ..
timeout: 5m
---

| Name | Command | Exit Code | CEL Validation |
|------|---------|-----------|----------------|
| Security matching and update regressions | go test ./deps/... ./imageupdate ./cmd/repomap | 0 | stdout.contains("ok") |
| Build CLI | make build | 0 | exitCode == 0 |
| Security CLI help | .bin/repomap deps update --help | 0 | stdout.contains("--security") && stdout.contains("--repo") && stdout.contains("--recursive") && stdout.contains("--update") |
| Missing credentials fail visibly | env -u GITHUB_TOKEN -u GH_TOKEN .bin/repomap deps update --security --manager go --check | 1 | stderr.contains("GITHUB_TOKEN") |
