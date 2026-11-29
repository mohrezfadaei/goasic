package factory

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mohrezfadaei/goasic/internal/contextutil"
	"github.com/mohrezfadaei/goasic/miner"
	"github.com/mohrezfadaei/goasic/rpc"
)

const (
	// DefaultConcurrency is the maximum number of simultaneous detection probes.
	DefaultConcurrency = 32
	// DefaultMaxHosts limits targets in a scan unless explicitly overridden.
	DefaultMaxHosts = 4096
)

// ErrScanTooLarge indicates that the target count exceeds Scanner.MaxHosts.
var ErrScanTooLarge = errors.New("factory: scan exceeds host limit")

// ScanResult describes one attempted endpoint. On success, Miner is nonnil and
// Err is nil. On failure, Miner is nil and Err retains the detection error.
type ScanResult struct {
	Address string
	Miner   miner.Miner
	Err     error
}

// Scanner discovers miners with bounded concurrency. Its zero value is usable.
// Configure fields before use; a configured Scanner may be used concurrently.
type Scanner struct {
	// Concurrency defaults to DefaultConcurrency when zero.
	Concurrency int
	// Timeout is the per-probe timeout and applies to returned backends as well.
	// Zero uses rpc.DefaultTimeout. A scan-wide deadline belongs on the context.
	Timeout time.Duration
	// MaxHosts defaults to DefaultMaxHosts when zero.
	MaxHosts int
	// Port applies only to ScanSubnet. Zero uses rpc.DefaultPort.
	Port uint16
}

// Scan probes explicit host:port endpoints. Exact duplicates are probed once.
// Results retain first-occurrence input order, including failed probes. Invalid
// input is rejected before any network I/O. Per-endpoint failures are returned
// in ScanResult.Err, not as the overall error.
//
// Cancellation interrupts active probes and stops scheduling new ones. Partial
// results contain only attempted endpoints; the overall error wraps ctx.Err().
func (s Scanner) Scan(ctx context.Context, addresses []string) ([]ScanResult, error) {
	settings, err := s.settings()
	if err != nil {
		return nil, err
	}
	targets := make([]string, 0, min(len(addresses), settings.MaxHosts))
	seen := make(map[string]bool)
	for _, address := range addresses {
		if seen[address] {
			continue
		}
		host, port, err := net.SplitHostPort(address)
		if err != nil || strings.TrimSpace(host) == "" {
			return nil, fmt.Errorf("factory: invalid host:port endpoint %q", address)
		}
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return nil, fmt.Errorf("factory: invalid numeric port in endpoint %q", address)
		}
		if len(targets) == settings.MaxHosts {
			return nil, ErrScanTooLarge
		}
		seen[address] = true
		targets = append(targets, address)
	}
	return settings.scan(ctx, targets)
}

// ScanSubnet probes a CIDR range in ascending address order. Host bits in cidr
// are masked. IPv4 network and broadcast addresses are omitted for prefixes
// /0 through /30; /31 and /32 include all addresses. IPv6 includes all addresses.
// IPv4-mapped IPv6 prefixes are rejected. Oversized ranges are rejected before
// allocating target storage or performing network I/O.
// Result and cancellation semantics are the same as Scan.
func (s Scanner) ScanSubnet(ctx context.Context, cidr string) ([]ScanResult, error) {
	settings, err := s.settings()
	if err != nil {
		return nil, err
	}
	addresses, err := subnetAddresses(cidr, settings.Port, settings.MaxHosts)
	if err != nil {
		return nil, err
	}
	return settings.scan(ctx, addresses)
}

func (s Scanner) settings() (Scanner, error) {
	if s.Concurrency < 0 || s.Timeout < 0 || s.MaxHosts < 0 {
		return Scanner{}, errors.New("factory: concurrency, timeout, and host limit must not be negative")
	}
	if s.Concurrency == 0 {
		s.Concurrency = DefaultConcurrency
	}
	if s.Timeout == 0 {
		s.Timeout = rpc.DefaultTimeout
	}
	if s.MaxHosts == 0 {
		s.MaxHosts = DefaultMaxHosts
	}
	if s.Port == 0 {
		s.Port = rpc.DefaultPort
	}
	return s, nil
}

func (s Scanner) scan(ctx context.Context, addresses []string) ([]ScanResult, error) {
	if err := contextutil.Err(ctx); err != nil {
		return nil, fmt.Errorf("factory: scan: %w", err)
	}
	results := make([]ScanResult, len(addresses))
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(s.Concurrency, len(addresses)) {
		workers.Go(func() {
			for index := range jobs {
				if contextutil.Err(ctx) != nil {
					return
				}
				backend, err := detect(ctx, addresses[index], s.Timeout)
				results[index] = ScanResult{Address: addresses[index], Miner: backend, Err: err}
			}
		})
	}

schedule:
	for index := range addresses {
		if contextutil.Err(ctx) != nil {
			break
		}
		select {
		case jobs <- index:
		case <-ctx.Done():
			break schedule
		}
	}
	close(jobs)
	workers.Wait()

	// Each worker owns a distinct slot; compaction happens after all writes end.
	completed := results[:0]
	for _, result := range results {
		if result.Address != "" {
			completed = append(completed, result)
		}
	}
	if err := contextutil.Err(ctx); err != nil {
		return completed, fmt.Errorf("factory: scan: %w", err)
	}
	return completed, nil
}

func subnetAddresses(cidr string, port uint16, maxHosts int) ([]string, error) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil {
		return nil, fmt.Errorf("factory: invalid CIDR: %w", err)
	}
	if prefix.Addr().Is4In6() {
		return nil, errors.New("factory: IPv4-mapped IPv6 prefixes are unsupported")
	}
	prefix = prefix.Masked()
	hostBits := prefix.Addr().BitLen() - prefix.Bits()
	if hostBits >= 64 {
		return nil, ErrScanTooLarge
	}
	count := uint64(1) << hostBits
	first := prefix.Addr()
	if first.Is4() && prefix.Bits() <= 30 {
		first = first.Next()
		count -= 2
	}
	if count > uint64(maxHosts) {
		return nil, ErrScanTooLarge
	}
	addresses := make([]string, 0, int(count))
	for range int(count) {
		addresses = append(addresses, netip.AddrPortFrom(first, port).String())
		first = first.Next()
	}
	return addresses, nil
}
