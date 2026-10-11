# GoASIC

A simplified and standardized interface for Bitcoin ASICs. GoASIC is inspired by [PyASIC](https://github.com/UpstreamData/pyasic) and written in Go.

## Status

The `rpc` package provides a JSON-over-TCP client for CGMiner-compatible APIs.
The `miner` package adds read-only CGMiner monitoring with normalized firmware
identity, summary counters, and pool data. `factory.Detect` probes an individual
endpoint. Configuration, hardware catalogs, and subnet scanning remain to be
implemented. No external dependencies are required.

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

The `justfile` also exposes `build`, `test`, `vet`, and `fmt` recipes.
Tests use local TCP fake servers and do not require live mining hardware.
