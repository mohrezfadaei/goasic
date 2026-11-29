package monitor_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mohrezfadaei/goasic/data"
	"github.com/mohrezfadaei/goasic/device"
	"github.com/mohrezfadaei/goasic/monitor"
)

type testBackend struct {
	query func(context.Context) (data.Summary, error)
}

func (*testBackend) Address() string { return "127.0.0.1:4028" }
func (b *testBackend) Summary(ctx context.Context) (data.Summary, error) {
	return b.query(ctx)
}
func (*testBackend) Identify(context.Context) (device.Identity, error) {
	return device.Identity{}, errors.New("unexpected identity query")
}
func (*testBackend) Pools(context.Context) ([]data.Pool, error) {
	return nil, errors.New("unexpected pool query")
}

func TestWatchRecoversFromQueryErrors(t *testing.T) {
	wantErr := errors.New("temporary outage")
	var calls int
	backend := &testBackend{query: func(context.Context) (data.Summary, error) {
		calls++
		if calls == 2 {
			return data.Summary{}, wantErr
		}
		accepted := uint64(calls)
		return data.Summary{AcceptedShares: &accepted}, nil
	}}
	var samples []monitor.Sample
	before := time.Now()
	err := monitor.Watch(context.Background(), backend, monitor.Options{Count: 3, Interval: time.Millisecond}, func(sample monitor.Sample) error {
		samples = append(samples, sample)
		return nil
	})
	if err != nil || len(samples) != 3 || calls != 3 {
		t.Fatalf("watch delivered %d samples in %d calls: %v", len(samples), calls, err)
	}
	for index, sample := range samples {
		if sample.Address != backend.Address() || sample.ObservedAt.Location() != time.UTC ||
			sample.ObservedAt.Before(before) || sample.ObservedAt.After(time.Now()) {
			t.Fatalf("incorrect sample metadata: %+v", sample)
		}
		if index == 1 {
			if !errors.Is(sample.Err, wantErr) || sample.Summary != nil {
				t.Fatalf("failed sample = %+v", sample)
			}
		} else if sample.Err != nil || sample.Summary == nil || sample.Summary.AcceptedShares == nil || *sample.Summary.AcceptedShares != uint64(index+1) {
			t.Fatalf("successful sample = %+v", sample)
		}
	}
}

func TestWatchFirstSampleIsImmediate(t *testing.T) {
	backend := &testBackend{query: func(context.Context) (data.Summary, error) { return data.Summary{}, nil }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- monitor.Watch(ctx, backend, monitor.Options{Count: 1, Interval: time.Hour}, func(monitor.Sample) error { return nil })
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("first sample waited for the interval or finite session waited after its final sample")
	}
}

func TestWatchWaitsAfterDelivery(t *testing.T) {
	const interval = 20 * time.Millisecond
	var starts, deliveries []time.Time
	backend := &testBackend{query: func(context.Context) (data.Summary, error) {
		starts = append(starts, time.Now())
		return data.Summary{}, nil
	}}
	err := monitor.Watch(context.Background(), backend, monitor.Options{Count: 2, Interval: interval}, func(monitor.Sample) error {
		deliveries = append(deliveries, time.Now())
		return nil
	})
	if err != nil || len(starts) != 2 || len(deliveries) != 2 {
		t.Fatalf("watch failed: starts %v, deliveries %v, error %v", starts, deliveries, err)
	}
	if delay := starts[1].Sub(deliveries[0]); delay < interval {
		t.Fatalf("next query began after %v, before interval %v", delay, interval)
	}
}

func TestWatchCancellationDuringRequest(t *testing.T) {
	started := make(chan struct{})
	backend := &testBackend{query: func(ctx context.Context) (data.Summary, error) {
		close(started)
		<-ctx.Done()
		return data.Summary{}, ctx.Err()
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- monitor.Watch(ctx, backend, monitor.Options{}, func(monitor.Sample) error {
			t.Error("interrupted query was emitted")
			return nil
		})
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("query did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not interrupt query")
	}
}

func TestWatchCancellationDuringWait(t *testing.T) {
	var calls atomic.Int32
	backend := &testBackend{query: func(context.Context) (data.Summary, error) {
		calls.Add(1)
		return data.Summary{}, nil
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- monitor.Watch(ctx, backend, monitor.Options{Interval: time.Hour}, func(monitor.Sample) error {
			cancel()
			return nil
		})
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || calls.Load() != 1 {
			t.Fatalf("wait cancellation: error %v, calls %d", err, calls.Load())
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not interrupt interval wait")
	}
}

func TestWatchEmitterFailure(t *testing.T) {
	wantErr := errors.New("consumer closed")
	var calls int
	backend := &testBackend{query: func(context.Context) (data.Summary, error) {
		calls++
		return data.Summary{}, nil
	}}
	err := monitor.Watch(context.Background(), backend, monitor.Options{}, func(monitor.Sample) error { return wantErr })
	if !errors.Is(err, wantErr) || calls != 1 {
		t.Fatalf("emit failure: error %v, calls %d", err, calls)
	}
}

func TestWatchCancellationDuringFinalSample(t *testing.T) {
	backend := &testBackend{query: func(context.Context) (data.Summary, error) { return data.Summary{}, nil }}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := monitor.Watch(ctx, backend, monitor.Options{Count: 1}, func(monitor.Sample) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("watch error = %v, want cancellation", err)
	}
}

func TestWatchValidationAndPreCancellation(t *testing.T) {
	backend := &testBackend{query: func(context.Context) (data.Summary, error) {
		t.Error("invalid or cancelled watch queried backend")
		return data.Summary{}, nil
	}}
	emit := func(monitor.Sample) error { return nil }
	for _, options := range []monitor.Options{{Count: -1}, {Interval: -1}} {
		if err := monitor.Watch(context.Background(), backend, options, emit); err == nil {
			t.Fatalf("accepted invalid options: %+v", options)
		}
	}
	if err := monitor.Watch(context.Background(), nil, monitor.Options{}, emit); err == nil {
		t.Fatal("accepted nil backend")
	}
	if err := monitor.Watch(context.Background(), backend, monitor.Options{}, nil); err == nil {
		t.Fatal("accepted nil emitter")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := monitor.Watch(ctx, backend, monitor.Options{}, emit); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context cancellation", err)
	}
}
