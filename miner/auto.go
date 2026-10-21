package miner

import (
	"context"
	"errors"
	"strings"

	"github.com/mohrezfadaei/goasic/data"
	"github.com/mohrezfadaei/goasic/device"
	"github.com/mohrezfadaei/goasic/rpc"
)

// New copies a client and returns a backend for CGMiner, BMMiner, or Whatsminer.
// Whatsminer fallbacks require an invalid-command reply explicitly identifying
// Whatsminer. Other API errors and transport errors are returned unchanged.
func New(client rpc.Client) Miner {
	return &compatibleMiner{NewCGMiner(client)}
}

type compatibleMiner struct{ *CGMiner }

func (m *compatibleMiner) Identify(ctx context.Context) (device.Identity, error) {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	identity, err := m.CGMiner.Identify(ctx)
	if whatsminerCommandError(err) {
		return NewWhatsminer(m.client).Identify(ctx)
	}
	return identity, err
}

func (m *compatibleMiner) Summary(ctx context.Context) (data.Summary, error) {
	ctx, cancel := m.operationContext(ctx)
	defer cancel()
	summary, err := m.CGMiner.Summary(ctx)
	if whatsminerCommandError(err) {
		return NewWhatsminer(m.client).Summary(ctx)
	}
	return summary, err
}

func whatsminerCommandError(err error) bool {
	var apiErr *rpc.APIError
	if !errors.As(err, &apiErr) || apiErr.Status.Code != 14 ||
		!strings.Contains(strings.ToLower(apiErr.Status.Description), "whatsminer") {
		return false
	}
	message := strings.ToLower(strings.TrimSpace(apiErr.Status.Message))
	return message == "invalid cmd" || message == "invalid command"
}

func (m *compatibleMiner) operationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := m.client.Timeout
	if timeout < 0 {
		return context.WithCancel(ctx) // Leave invalid configuration reporting to RPC.
	}
	if timeout == 0 {
		timeout = rpc.DefaultTimeout
	}
	return context.WithTimeout(ctx, timeout)
}
