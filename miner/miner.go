// Package miner defines the standard miner control interface implemented
// by every vendor/firmware backend, porting pyasic's pyasic/miners.
package miner

import (
	"context"
	"errors"

	"github.com/mohrezfadaei/goasic/data"
	"github.com/mohrezfadaei/goasic/device"
)

var (
	// ErrUnsupportedFirmware indicates that no supported firmware was identified.
	ErrUnsupportedFirmware = errors.New("miner: unsupported firmware")
	// ErrInvalidResponse indicates that a reply cannot be normalized safely.
	ErrInvalidResponse = errors.New("miner: invalid response")
)

// Miner exposes read-only identity and monitoring queries. Each method performs
// a fresh request; results are not cached or sampled atomically across methods.
type Miner interface {
	Address() string
	Identify(context.Context) (device.Identity, error)
	Summary(context.Context) (data.Summary, error)
	Pools(context.Context) ([]data.Pool, error)
}
