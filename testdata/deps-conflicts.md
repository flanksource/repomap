---
cwd: ..
timeout: 180s
---

# Go dependency conflict recovery

| Name | Command | Exit Code | CEL Validation |
| --- | --- | --- | --- |
| Go resolution and index preservation | go test ./deps/internal/gitstage -count=1 | 0 | stdout.contains("ok") |
| Conflict options, previews and checksum regeneration | go test ./deps -run '^TestUpdateRegressions$' -ginkgo.focus='Go conflict recovery' -count=1 | 0 | stdout.contains("ok") |
| CLI options and dependency regressions | go test ./cmd/repomap -count=1 | 0 | stdout.contains("ok") |
| Build | make build | 0 | exitCode == 0 |
| Lint | make lint | 0 | exitCode == 0 |
