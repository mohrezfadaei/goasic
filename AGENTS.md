# Repository Guidelines

## Project Structure

- `cmd/goasic/` implements the read-only CLI, including JSON output and JSON Lines for `watch`.
- `rpc/` handles JSON-over-TCP requests. `miner/` implements the CGMiner, BMMiner, and Whatsminer monitoring adapters. Shared monitoring models live in `data/`, firmware identity in `device/`, and the configuration scaffold in `config/`.
- `factory/` detects miners and scans endpoint lists or subnets. `monitor/` implements cancellable polling.
- Go tests sit beside the code in `*_test.go`. Firmware reply fixtures live in `miner/testdata/`. The optional simulator harness is `scripts/test_asic_simulator.py`.

## Build and Development

Use the Go version in `go.mod`. The module uses only the standard library. Run commands from the repository root.

- `just build` builds all packages with `go build ./...`.
- `just cli` builds `bin/goasic`. Use `go run ./cmd/goasic -help` to see CLI usage.
- `just test` runs the test suite. Use `go test -race -cover ./...` for race detection and coverage.
- `just vet` runs static checks. `just fmt` lists unformatted files.

## Coding Style

Run `gofmt -w` on changed Go files and use its standard tab indentation. Use lowercase package names and Go's MixedCaps for identifiers, preserving initialisms such as `API` and `RPC`. Keep transport details in `rpc/` and firmware-specific decoding in `miner/`. Preserve hashes per second in shared models and use nil for optional metrics the firmware omits.

## Testing

Use Go's `testing` package and name tests `Test<Behavior>`, for example `TestWatchCancellationDuringRequest`. Use loopback TCP fakes and JSON fixtures so tests run without mining hardware. Run `go test ./miner -run TestWhatsminer` for focused adapter checks. Coverage is reported without a configured minimum. For simulator validation, follow the setup in `README.md`.

## Commits and Pull Requests

Use scoped commit subjects with an imperative verb, following the Git history. Examples include `fix(rpc): decode whatsminer scalar status envelopes` and `feat(cli): stream timestamped monitoring samples as json lines`. In pull requests, explain what changed and why, list the checks you ran, and link related issues when available. Include sample CLI output when changing output or exit behavior.
