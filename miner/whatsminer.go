package miner

import (
	"context"
	"math"
	"math/bits"
	"strings"

	"github.com/mohrezfadaei/goasic/data"
	"github.com/mohrezfadaei/goasic/device"
	"github.com/mohrezfadaei/goasic/rpc"
)

// Whatsminer implements the read-only get_version, devdetails, devs, and pools
// API commands.
// Authentication and encrypted control commands are not implemented.
type Whatsminer struct {
	base *CGMiner
}

var _ Miner = (*Whatsminer)(nil)

// NewWhatsminer copies a configured RPC client for a Whatsminer endpoint.
func NewWhatsminer(client rpc.Client) *Whatsminer {
	return &Whatsminer{base: NewCGMiner(client)}
}

// Address returns the miner's host:port endpoint.
func (m *Whatsminer) Address() string { return m.base.Address() }

// Identify returns BTMiner firmware and API versions from get_version. The
// Whatsminer API is specific to MicroBT. The hardware model comes from
// devdetails; if that query fails for any reason, the model is left empty.
func (m *Whatsminer) Identify(ctx context.Context) (device.Identity, error) {
	var version struct {
		API      string `json:"api_ver"`
		RPC      string `json:"rpc_ver"`
		Firmware string `json:"fw_ver"`
	}
	if err := m.base.query(ctx, "get_version", "Msg", &version); err != nil {
		return device.Identity{}, err
	}
	api := strings.TrimSpace(version.API)
	if api == "" {
		api = strings.TrimSpace(version.RPC)
	}
	api = strings.TrimPrefix(api, "whatsminer v")
	fw := strings.TrimSpace(version.Firmware)
	if api == "" || fw == "" {
		return device.Identity{}, invalid("get_version is missing firmware or API version")
	}
	identity := device.Identity{Firmware: "BTMiner", Version: fw, APIVersion: api, Make: "MicroBT"}
	var details []hardwareFields
	if err := m.base.query(ctx, "devdetails", "DEVDETAILS", &details); err == nil && len(details) > 0 {
		details[0].apply(&identity)
	}
	return identity, nil
}

// Pools returns the standard CGMiner-shaped pool data exposed by Whatsminer.
func (m *Whatsminer) Pools(ctx context.Context) ([]data.Pool, error) {
	return m.base.Pools(ctx)
}

// Summary sums per-board devs hashrates and counters. Uptime is the smallest
// board uptime. A total remains unknown if any board omits that metric.
func (m *Whatsminer) Summary(ctx context.Context) (data.Summary, error) {
	var boards []struct {
		ID             *uint32  `json:"ASC"`
		Elapsed        *uint64  `json:"Device Elapsed"`
		AverageMHS     *float64 `json:"MHS av"`
		Accepted       *uint64  `json:"Accepted"`
		Rejected       *uint64  `json:"Rejected"`
		HardwareErrors *uint64  `json:"Hardware Errors"`
	}
	if err := m.base.query(ctx, "devs", "DEVS", &boards); err != nil {
		return data.Summary{}, err
	}
	if len(boards) == 0 {
		return data.Summary{}, invalid("DEVS must contain at least one board")
	}
	seen := make(map[uint32]bool, len(boards))
	var result data.Summary
	counterTotals := [...]**uint64{&result.AcceptedShares, &result.RejectedShares, &result.HardwareErrors}
	var counterOverflow [len(counterTotals)]bool
	for index, board := range boards {
		if board.ID == nil || seen[*board.ID] {
			return data.Summary{}, invalid("DEVS contains missing or duplicate board IDs")
		}
		seen[*board.ID] = true
		if board.Elapsed == nil && board.AverageMHS == nil && board.Accepted == nil && board.Rejected == nil && board.HardwareErrors == nil {
			return data.Summary{}, invalid("DEVS board contains no supported metrics")
		}
		hashrate, err := normalizedHashrate(board.AverageMHS, nil, nil)
		if err != nil {
			return data.Summary{}, err
		}
		if index == 0 {
			result = data.Summary{
				UptimeSeconds: board.Elapsed, AverageHashrateHPS: hashrate,
				AcceptedShares: board.Accepted, RejectedShares: board.Rejected, HardwareErrors: board.HardwareErrors,
			}
			continue
		}
		if result.UptimeSeconds == nil || board.Elapsed == nil {
			result.UptimeSeconds = nil
		} else if *board.Elapsed < *result.UptimeSeconds {
			result.UptimeSeconds = board.Elapsed
		}
		if result.AverageHashrateHPS == nil || hashrate == nil {
			result.AverageHashrateHPS = nil
		} else {
			total := *result.AverageHashrateHPS + *hashrate
			result.AverageHashrateHPS = &total
		}
		for i, value := range [...]*uint64{board.Accepted, board.Rejected, board.HardwareErrors} {
			counter := counterTotals[i]
			if *counter == nil || value == nil {
				*counter = nil
				continue
			}
			total, carry := bits.Add64(**counter, *value, 0)
			counterOverflow[i] = counterOverflow[i] || carry != 0
			*counter = &total
		}
	}
	// An omitted board metric makes the aggregate unknown regardless of board order.
	if result.AverageHashrateHPS != nil && math.IsInf(*result.AverageHashrateHPS, 0) {
		return data.Summary{}, invalid("DEVS total hashrate overflows")
	}
	for i, total := range counterTotals {
		if *total != nil && counterOverflow[i] {
			return data.Summary{}, invalid("DEVS total share or hardware error counter overflows")
		}
	}
	return result, nil
}
