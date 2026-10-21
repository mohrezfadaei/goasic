// Package factory identifies miners at a given address and scans subnets
// for them, porting pyasic's MinerFactory and MinerNetwork.
package factory

import (
	"context"
	"fmt"
	"time"

	"github.com/mohrezfadaei/goasic/miner"
	"github.com/mohrezfadaei/goasic/rpc"
)

// Detect probes an explicit host:port endpoint with the version command and
// returns a supported read-only backend. Currently only CGMiner is supported.
// RPC defaults apply; use the context to impose a shorter detection deadline.
func Detect(ctx context.Context, address string) (miner.Miner, error) {
	return detect(ctx, address, 0)
}

func detect(ctx context.Context, address string, timeout time.Duration) (miner.Miner, error) {
	backend := miner.NewCGMiner(rpc.Client{Address: address, Timeout: timeout})
	if _, err := backend.Identify(ctx); err != nil {
		return nil, fmt.Errorf("factory: detect: %w", err)
	}
	return backend, nil
}
