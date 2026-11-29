package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/mohrezfadaei/goasic/data"
	"github.com/mohrezfadaei/goasic/miner"
	"github.com/mohrezfadaei/goasic/monitor"
	"github.com/mohrezfadaei/goasic/rpc"
)

type watchRecord struct {
	Address    string        `json:"address"`
	ObservedAt time.Time     `json:"observed_at"`
	Summary    *data.Summary `json:"summary,omitempty"`
	Error      string        `json:"error,omitempty"`
}

func runWatch(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := commandFlags("watch", "HOST:PORT", stderr)
	interval := flags.Duration("interval", monitor.DefaultInterval, "delay after each sample (must be positive)")
	count := flags.Int("count", 0, "number of samples, including failures (0 watches until cancelled)")
	timeout := flags.Duration("timeout", rpc.DefaultTimeout, "per-request timeout (must be positive)")
	deadline := flags.Duration("deadline", 0, "overall monitoring deadline (0 disables the deadline)")
	if code, ok := parseFlags(flags, args); !ok {
		return code
	}
	if flags.NArg() != 1 || !validEndpoint(flags.Arg(0)) {
		return usageError(stderr, "watch requires exactly one valid HOST:PORT; flags must precede the target")
	}
	if *interval <= 0 || *timeout <= 0 || *count < 0 || *deadline < 0 {
		return usageError(stderr, "interval and timeout must be positive; count and deadline must not be negative")
	}
	if *deadline > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *deadline)
		defer cancel()
	}
	backend := miner.New(rpc.Client{Address: flags.Arg(0), Timeout: *timeout})
	encoder := json.NewEncoder(stdout)
	hadErrors := false
	err := monitor.Watch(ctx, backend, monitor.Options{Interval: *interval, Count: *count}, func(sample monitor.Sample) error {
		record := watchRecord{Address: sample.Address, ObservedAt: sample.ObservedAt, Summary: sample.Summary}
		if sample.Err != nil {
			hadErrors = true
			record.Error = sample.Err.Error()
		}
		// A downstream reader can stop draining stdout while keeping it open.
		// Let the command exit on cancellation without waiting for that write.
		written := make(chan error, 1)
		go func() { written <- encoder.Encode(record) }()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-written:
			return err
		}
	})
	if err != nil {
		return reportError(stderr, err)
	}
	if hadErrors {
		return reportError(stderr, errors.New("one or more monitoring samples failed"))
	}
	return 0
}
