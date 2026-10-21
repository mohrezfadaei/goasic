# GoASIC

A simplified and standardized interface for Bitcoin ASICs. GoASIC is inspired by [PyASIC](https://github.com/UpstreamData/pyasic) and written in Go.

## Status

The `rpc` package provides a JSON-over-TCP client for CGMiner-compatible APIs.
The `miner` package adds read-only CGMiner monitoring with normalized firmware
identity, summary counters, and pool data. `factory.Detect` probes an individual
endpoint, while `factory.Scanner` discovers miners across endpoint lists and
subnets. Configuration and hardware catalogs remain to be implemented.
No external dependencies are required.

## Command-line usage

The read-only CLI lives in `cmd/goasic`. Build it with `just cli` or:

```sh
go build -o bin/goasic ./cmd/goasic
bin/goasic -help
bin/goasic identify 192.0.2.10:4028
bin/goasic summary -timeout 2s 192.0.2.10:4028
bin/goasic pools 192.0.2.10:4028
bin/goasic watch -interval 10s -count 6 192.0.2.10:4028
bin/goasic scan -timeout 1s -deadline 30s -concurrency 16 -cidr 192.0.2.0/24
bin/goasic scan 192.0.2.10:4028 192.0.2.11:4028
```

Use `go run ./cmd/goasic -help` without building a binary. Flags must precede
positional targets. All commands emit indented JSON on stdout and diagnostics
on stderr. `identify`, `summary`, and `pools` return the corresponding normalized
library values; their `-timeout` defaults to five seconds.

`scan` accepts either `-cidr` or explicit endpoints. Its options mirror the
scanner: `-concurrency`, `-timeout`, `-max-hosts`, and subnet-only `-port`.
`-deadline` limits the entire scan; it defaults to no overall deadline. The scan
report contains `complete` and a `results` array whose entries include `address`,
`detected`, and an optional `error` string. It retains failed probes and partial
results after cancellation. Ctrl+C and termination signals cancel active work.

Exit codes are `0` for successful commands or completed scans, `1` for operational
errors (including overall deadline expiry), `2` for invalid arguments, and `130`
for cancellation. A completed scan exits successfully even if no miners are
found or individual probes fail; inspect each result's `detected` and `error`.

## Continuous monitoring

`watch` emits one compact JSON object per line so it can stream into scripts or
a log file. The first summary query starts immediately. Each record contains
`address`, the UTC completion timestamp `observed_at`, and either `summary` or
an `error` string. Successful samples use the same units and optional fields as
the `summary` command.

```sh
bin/goasic watch -interval 5s -timeout 2s -count 12 192.0.2.10:4028
bin/goasic watch -interval 30s -deadline 10m 192.0.2.10:4028 > samples.jsonl
```

`-interval` defaults to ten seconds and is measured after each record is written.
Requests never overlap. `-count` defaults to zero (unlimited); query failures
count toward the limit. Temporary failures produce error records and polling
continues, allowing later samples to capture recovery. A finite watch exits with
code `1` if any sample failed, even if subsequent queries recovered; otherwise
it exits with `0`. Overall deadline expiry exits with `1`, and cancellation exits
with `130`, preserving already written lines. An interrupted query does not
produce an additional sample. Output failures stop polling.

Go applications can use `monitor.Watch(ctx, backend, options, emit)` with any
`miner.Miner`. `monitor.Options` controls the interval and sample count. The
callback receives a `monitor.Sample` containing the normalized summary or the
original query error, retaining support for `errors.Is` and `errors.As`.
Callbacks run sequentially; returning an error stops the session. The backend
controls individual request timeouts, while the context bounds the whole watch.
Completing the requested count returns nil; library callers choose their own
policy for failed samples.

## Read normalized monitoring data

```go
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/mohrezfadaei/goasic/factory"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	backend, err := factory.Detect(ctx, "192.0.2.10:4028")
	if err != nil {
		log.Fatal(err)
	}
	summary, err := backend.Summary(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if summary.AverageHashrateHPS != nil {
		fmt.Printf("Average hashrate: %.2f TH/s\n", *summary.AverageHashrateHPS/1e12)
	}
	pools, err := backend.Pools(ctx)
	if err != nil {
		log.Fatal(err)
	}
	for _, pool := range pools {
		fmt.Printf("Pool %d: %s (%s)\n", pool.ID, pool.URL, pool.Status)
	}
}
```

`miner.Miner` exposes `Address`, `Identify`, `Summary`, and `Pools`. Each query
fetches fresh data. Summary hashrates use hashes per second; optional numeric
fields are pointers so an absent metric remains distinct from a reported zero.
Share counters retain integer precision. Pool order and IDs follow the firmware,
including gaps in IDs.

Detection currently requires a `VERSION` reply with nonempty `CGMiner` and `API`
fields. It identifies firmware, not the ASIC's model or manufacturer. BMMiner,
BTMiner, and other vendor-specific payloads are not yet normalized. Malformed
monitoring data returns `miner.ErrInvalidResponse`; unknown firmware returns
`miner.ErrUnsupportedFirmware`. RPC and context errors remain accessible through
`errors.As` and `errors.Is`.

For custom request limits, construct a backend directly with
`miner.NewCGMiner(rpc.Client{Address: "192.0.2.10:4028", Timeout: 2*time.Second})`.
The backend copies the configuration and supports concurrent queries. For raw
sections and firmware-specific fields, use the RPC client below.

## Discover miners

Use `factory.Scanner` to scan a CIDR range, or call `Scan` with a list of explicit
`host:port` endpoints. The following code can run inside the `main` function
above, using its context to bound the entire scan:

```go
scanner := factory.Scanner{Concurrency: 16, Timeout: 2 * time.Second}
results, scanErr := scanner.ScanSubnet(ctx, "192.0.2.0/24")
for _, result := range results {
	if result.Err != nil {
		continue // Failed probes remain available for inspection.
	}
	fmt.Printf("Found miner at %s\n", result.Miner.Address())
}
if scanErr != nil {
	log.Printf("Scan stopped: %v", scanErr)
}
```

The zero-value scanner uses 32 concurrent probes, a five-second timeout per
probe, a 4,096-host limit, and subnet port `4028`. Configure `Concurrency`,
`Timeout`, `MaxHosts`, and `Port` to override these defaults. Returned backends
retain the configured timeout for later monitoring queries. `Port` applies only
to subnet scans; endpoint lists specify their own ports.

Results include both detected miners and failed probes, preserving endpoint
input order or ascending subnet address order. `Scan` removes exact duplicate
strings. Endpoint errors, including unsupported firmware and per-probe timeouts,
are stored in `ScanResult.Err`; they do not fail the entire scan. Cancellation
returns partial results for attempted endpoints together with a context error.
Unattempted endpoints are omitted. Input and settings are validated before
network I/O; oversized ranges return `factory.ErrScanTooLarge`.

IPv4 subnet scans omit network and broadcast addresses through `/30`, include
both `/31` addresses following [RFC 3021](https://www.rfc-editor.org/rfc/rfc3021.html),
and support individual `/32` hosts. IPv6 scans include every address in the
specified range, subject to the same host limit. Prefixes with host bits are
masked to their network boundary. IPv4-mapped IPv6 prefixes are rejected; use
ordinary IPv4 CIDR notation for those targets.

## Query a miner

The miner must have its API enabled and allow connections from your machine.
Use an explicit `host:port` address (CGMiner defaults to port `4028`).

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/mohrezfadaei/goasic/rpc"
)

func main() {
	client := rpc.NewClient("192.0.2.10:4028")
	response, err := client.Do(context.Background(), rpc.Request{Command: "summary"})
	if err != nil {
		log.Fatal(err)
	}
	var summary []struct {
		Elapsed  int64   `json:"Elapsed"`
		Hashrate float64 `json:"MHS av"`
	}
	if err := response.Decode("SUMMARY", &summary); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%+v\n", summary)
}
```

Set `Request.Parameter` for commands requiring an argument, such as
`rpc.Request{Command: "check", Parameter: "summary"}`. Empty parameters are
omitted. Responses retain each section as `json.RawMessage` so callers can
decode firmware-specific fields without losing numeric precision.

Each request uses a new connection, a five-second timeout, and a 4 MiB response
limit. Configure `Client.Timeout` and `Client.MaxResponseBytes` before sharing
a client between goroutines; zero values use these defaults. Context cancellation
interrupts in-flight I/O. Responses may end with a NUL byte or connection close.
Commands are never retried automatically.

For single-command replies, miner `E` and `F` statuses return an `*rpc.APIError`
alongside the response; warnings remain available in `STATUS`. Use `errors.As`
to inspect miner errors and `errors.Is` for context errors or
`rpc.ErrResponseTooLarge`. Combined commands preserve nested sections, but their
nested status values must be inspected by the caller. Vendor-specific protocol
extensions and malformed firmware JSON are not normalized.

Protocol reference: [CGMiner API documentation](https://github.com/ckolivas/cgminer/blob/master/API-README).

## Development

Use the Go version specified in `go.mod` (`1.27.1`). From the repository root:

```sh
go build ./...
go test -race -cover ./...
go vet ./...
gofmt -l .
```

The `justfile` also exposes `build`, `cli`, `test`, `vet`, and `fmt` recipes.
Tests use local TCP fake servers and do not require live mining hardware.
