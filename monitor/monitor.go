// Package monitor polls normalized miner metrics without overlapping requests.
package monitor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mohrezfadaei/goasic/data"
	"github.com/mohrezfadaei/goasic/internal/contextutil"
	"github.com/mohrezfadaei/goasic/miner"
)

// DefaultInterval is the delay between completed samples and the next request.
const DefaultInterval = 10 * time.Second

// Options configures a polling session. Its zero value polls until cancelled.
type Options struct {
	// Interval is the delay after delivering each sample. Zero uses DefaultInterval.
	Interval time.Duration
	// Count limits delivered samples, including failed queries. Zero is unlimited.
	Count int
}

// Sample contains one query result. ObservedAt is the UTC time at which the
// query completed. Exactly one of Summary and Err is nonnil.
type Sample struct {
	Address    string
	ObservedAt time.Time
	Summary    *data.Summary
	Err        error
}

// Watch queries backend immediately, delivers each result to emit, and waits
// for the configured interval before querying again. Queries and callbacks are
// sequential. Query failures are delivered as samples and do not stop polling.
// The backend controls each request's timeout; ctx controls the whole session.
//
// Cancellation interrupts requests and interval waits; an interrupted query is
// not emitted as a sample. An emit error stops polling and is returned with its
// error chain preserved. Completing Count samples returns nil even if some
// queries failed; callers inspect Sample.Err to decide their failure policy.
func Watch(ctx context.Context, backend miner.Miner, options Options, emit func(Sample) error) error {
	if backend == nil || emit == nil {
		return errors.New("monitor: backend and emit callback are required")
	}
	if options.Interval < 0 || options.Count < 0 {
		return errors.New("monitor: interval and count must not be negative")
	}
	if options.Interval == 0 {
		options.Interval = DefaultInterval
	}
	for delivered := 0; ; delivered++ {
		if err := contextutil.Err(ctx); err != nil {
			return fmt.Errorf("monitor: watch: %w", err)
		}
		summary, queryErr := backend.Summary(ctx)
		if err := contextutil.Err(ctx); err != nil {
			return fmt.Errorf("monitor: watch: %w", err)
		}
		sample := Sample{Address: backend.Address(), ObservedAt: time.Now().UTC(), Err: queryErr}
		if queryErr == nil {
			sample.Summary = &summary
		}
		if err := emit(sample); err != nil {
			return fmt.Errorf("monitor: emit sample: %w", err)
		}
		if err := contextutil.Err(ctx); err != nil {
			return fmt.Errorf("monitor: watch: %w", err)
		}
		if options.Count > 0 && delivered == options.Count-1 {
			return nil
		}
		timer := time.NewTimer(options.Interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("monitor: watch: %w", ctx.Err())
		case <-timer.C:
		}
	}
}
