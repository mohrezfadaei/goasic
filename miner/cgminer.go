package miner

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/mohrezfadaei/goasic/data"
	"github.com/mohrezfadaei/goasic/device"
	"github.com/mohrezfadaei/goasic/rpc"
)

// CGMiner implements CGMiner and BMMiner version, summary, and pools commands.
type CGMiner struct {
	client rpc.Client
}

var _ Miner = (*CGMiner)(nil)

// NewCGMiner copies a configured RPC client. The resulting backend may be used
// concurrently and does not modify the original client's configuration.
func NewCGMiner(client rpc.Client) *CGMiner {
	return &CGMiner{client: client}
}

// Address returns the miner's host:port endpoint.
func (m *CGMiner) Address() string { return m.client.Address }

// Identify reads CGMiner or BMMiner firmware identity from the version command.
func (m *CGMiner) Identify(ctx context.Context) (device.Identity, error) {
	var versions []struct {
		CGMiner string `json:"CGMiner"`
		BMMiner string `json:"BMMiner"`
		API     string `json:"API"`
	}
	if err := m.query(ctx, "version", "VERSION", &versions); err != nil {
		return device.Identity{}, err
	}
	if len(versions) != 1 {
		return device.Identity{}, invalid("VERSION must contain exactly one entry")
	}
	version := strings.TrimSpace(versions[0].CGMiner)
	firmware := "CGMiner"
	if bmVersion := strings.TrimSpace(versions[0].BMMiner); bmVersion != "" {
		firmware, version = "BMMiner", bmVersion
	}
	if version == "" {
		return device.Identity{}, ErrUnsupportedFirmware
	}
	api := strings.TrimSpace(versions[0].API)
	if api == "" {
		return device.Identity{}, invalid("VERSION is missing the API version")
	}
	return device.Identity{Firmware: firmware, Version: version, APIVersion: api}, nil
}

// Summary returns the miner-wide counters and average hashrate. Missing fields
// remain nil, and negative counters or invalid hashrates return an error.
func (m *CGMiner) Summary(ctx context.Context) (data.Summary, error) {
	var summaries []struct {
		Elapsed        *uint64  `json:"Elapsed"`
		AverageMHS     *float64 `json:"MHS av"`
		AverageGHS     *float64 `json:"GHS av"`
		AverageTHS     *float64 `json:"THS av"`
		Accepted       *uint64  `json:"Accepted"`
		Rejected       *uint64  `json:"Rejected"`
		HardwareErrors *uint64  `json:"Hardware Errors"`
	}
	if err := m.query(ctx, "summary", "SUMMARY", &summaries); err != nil {
		return data.Summary{}, err
	}
	if len(summaries) != 1 {
		return data.Summary{}, invalid("SUMMARY must contain exactly one entry")
	}
	s := summaries[0]
	if s.Elapsed == nil && s.AverageMHS == nil && s.AverageGHS == nil && s.AverageTHS == nil && s.Accepted == nil && s.Rejected == nil && s.HardwareErrors == nil {
		return data.Summary{}, invalid("SUMMARY contains no supported metrics")
	}
	hashrate, err := normalizedHashrate(s.AverageMHS, s.AverageGHS, s.AverageTHS)
	if err != nil {
		return data.Summary{}, err
	}
	return data.Summary{
		UptimeSeconds: s.Elapsed, AverageHashrateHPS: hashrate,
		AcceptedShares: s.Accepted, RejectedShares: s.Rejected,
		HardwareErrors: s.HardwareErrors,
	}, nil
}

// Pools returns configured pools in firmware order. An empty array is valid;
// missing IDs, duplicate IDs, and negative counters return an error.
func (m *CGMiner) Pools(ctx context.Context) ([]data.Pool, error) {
	var pools []struct {
		ID       *uint32 `json:"POOL"`
		URL      string  `json:"URL"`
		User     string  `json:"User"`
		Status   string  `json:"Status"`
		Priority *uint32 `json:"Priority"`
		Accepted *uint64 `json:"Accepted"`
		Rejected *uint64 `json:"Rejected"`
	}
	if err := m.query(ctx, "pools", "POOLS", &pools); err != nil {
		return nil, err
	}
	if pools == nil {
		return nil, invalid("POOLS must be an array")
	}
	result := make([]data.Pool, 0, len(pools))
	seen := make(map[uint32]bool, len(pools))
	for _, p := range pools {
		if p.ID == nil {
			return nil, invalid("POOL is missing its ID")
		}
		if seen[*p.ID] {
			return nil, invalid("POOLS contains duplicate IDs")
		}
		seen[*p.ID] = true
		result = append(result, data.Pool{
			ID: *p.ID, URL: p.URL, User: p.User, Status: p.Status,
			Priority: p.Priority, AcceptedShares: p.Accepted, RejectedShares: p.Rejected,
		})
	}
	return result, nil
}

func (m *CGMiner) query(ctx context.Context, command, section string, target any) error {
	response, err := m.client.Do(ctx, rpc.Request{Command: command})
	if errors.Is(err, rpc.ErrInvalidResponse) {
		return fmt.Errorf("%w: %s: %w", ErrInvalidResponse, command, err)
	}
	if err != nil {
		return fmt.Errorf("miner: %s: %w", command, err)
	}
	statuses, err := response.Statuses()
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalidResponse, command, err)
	}
	if len(statuses) == 0 {
		return invalid(command + " has no status entries")
	}
	for _, status := range statuses {
		if status.Status != "S" && status.Status != "I" && status.Status != "W" {
			return invalid(command + " has an unknown status")
		}
	}
	if err := response.Decode(section, target); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalidResponse, command, err)
	}
	return nil
}

func normalizedHashrate(mhs, ghs, ths *float64) (*float64, error) {
	var result *float64
	for index, rate := range []*float64{mhs, ghs, ths} {
		if rate == nil {
			continue
		}
		hps := *rate * []float64{1e6, 1e9, 1e12}[index]
		if hps < 0 || math.IsInf(hps, 0) || math.IsNaN(hps) {
			return nil, invalid("invalid average hashrate")
		}
		if result != nil && math.Abs(*result-hps) > math.Max(math.Abs(*result), math.Abs(hps))*1e-6 {
			return nil, invalid("conflicting average hashrate units")
		}
		result = &hps
	}
	return result, nil
}

func invalid(reason string) error {
	return fmt.Errorf("%w: %s", ErrInvalidResponse, reason)
}
