# nightwatch-go

An OpenTelemetry based Nightwatch client for Go and Goravel. It sends the same records as `laravel/nightwatch`
v1.30.3 to Omni. Read `README.md` for the design and the span to record table.

## Commands

```sh
golangci-lint run ./...                      # must report 0 issues
go vet ./...
go test -race -covermode=atomic -coverprofile=coverage.out ./... && sh scripts/coverage-gate.sh 80 coverage.out
cd example/goravel && go test -run TestExample .     # end to end; needs Redis DB 15
cd laravelgo && golangci-lint run ./... && go test -race ./... && bash ../scripts/vulncheck.sh laravelgo
go run ./cmd/omni-capture -addr 127.0.0.1:2601 -dir ./capture
go run ./cmd/nwdiff -golden <laravel dir> -go <go dir>
```

Go 1.26, toolchain go1.27.4 (`GOTOOLCHAIN=auto`). Pin OpenTelemetry to the versions Goravel uses (otel 1.44, log 0.20). The `laravelgo` module has its own `go.mod` (Go 1.27, otel log 1.47).

## Layout

- Root package `nightwatch`: config, hash and `_group` helpers, translator (spans and logs to records), sender,
  instrumentation helpers. It must not import Goravel, Laravel Go, or the OpenTelemetry log API
  (`go.opentelemetry.io/otel/log`, `.../sdk/log`): log lines reach it as `nightwatch.LogRecord`. `depguard` enforces it.
- `otellogs/`: turns OpenTelemetry log records (log API v0.20) into `LogRecord`s. Only Goravel apps import it.
- `goravel/`: the Goravel adapter (provider, middleware, wrappers).
- `laravelgo/`: the Laravel Go adapter, a nested module (`replace` to the root). It may not import `goravel` or
  `otellogs`. `go test ./...` and `golangci-lint` at the root skip it: run them inside `laravelgo/` too.
- `internal/omnirules`: port of Omni's ingest decoder plus storage rules. `internal/capture`, `internal/nwdiff`: tool logic.
- `cmd/`: thin mains. `example/goravel`: separate Go module with the end to end test.

## Rules

- Test first. Test through the public seams: `Translator`, `Sender`, `Client`, the helpers, the adapter wrappers.
- Functions under 50 lines, files 200 to 400 lines (800 max), no deep nesting. Wrap errors with `%w`.
- No debug prints, no hardcoded secrets. Return new values instead of changing inputs.
- Records must never hold `null`. `_group` is 32 hex or empty. Durations are microseconds, timestamps float seconds.
- Redact headers and payloads before data leaves the process. Payload capture stays off by default.
- The example and its test must start few processes and stop all of them (`t.Cleanup`). Goravel retries a failing
  job at once and without limit unless the job has `ShouldRetry`; always give example jobs one.
- No package level mutable state: the Goravel client lives in the container (`nwgoravel.BindingClient`), the memory
  reading in the Translator.
- Goravel keys service providers by their `%T` name. The provider is `NightwatchServiceProvider` on purpose: never export a type
  called `ServiceProvider` from a package named `goravel`, it would collide with every other such package.
- Do not push or tag without the owner asking.

## Docs: keep closing the gap with laravel/nightwatch

`docs/` is this package's documentation. It ships inside the Go module and is published at https://go.vortechron.com/nightwatch (Markdown for agents: https://go.vortechron.com/llms.txt). Agents learn the package from it, so keep it right and complete.

- Every change ships its docs in the same branch: the feature's page, `docs/laravel-to-go.md`, `docs/differences.md`, the README feature list and CHANGELOG. Every Go snippet compiles.
- Each time you touch a feature, open the official docs of laravel/nightwatch for it and compare. Close a small gap now, or list it in `docs/differences.md` with the reason. That file is this package's list of what is still missing or different.
- Had to read the source to learn how something works? Put the answer in the docs page that should have held it.
- Format: the same shape as the laravel/docs repo. `docs/documentation.md` is the sidebar, one page per feature, GitHub alerts (`> [!NOTE]`) for notes and warnings.
