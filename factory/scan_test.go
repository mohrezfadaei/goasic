package factory

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mohrezfadaei/goasic/miner"
	"github.com/mohrezfadaei/goasic/rpc"
)

const versionReply = `{"STATUS":[{"STATUS":"S"}],"VERSION":[{"CGMiner":"4.11.1","API":"3.7"}]}`

func versionServer(t *testing.T, handler func(net.Conn)) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return serveVersions(t, listener, handler)
}

func serveVersions(t *testing.T, listener net.Listener, handler func(net.Conn)) string {
	t.Helper()
	done := make(chan struct{})
	var connections sync.WaitGroup
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Go(func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
				var request rpc.Request
				if err := json.NewDecoder(conn).Decode(&request); err != nil {
					t.Errorf("read detection request: %v", err)
					return
				}
				if request.Command != "version" || request.Parameter != "" {
					t.Errorf("unexpected detection request: %+v", request)
					return
				}
				handler(conn)
			})
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
		connections.Wait()
	})
	return listener.Addr().String()
}

func writeVersion(conn net.Conn) { _, _ = io.WriteString(conn, versionReply+"\x00") }

func TestScanResults(t *testing.T) {
	var successes atomic.Int32
	success := versionServer(t, func(conn net.Conn) {
		successes.Add(1)
		writeVersion(conn)
	})
	unsupported := versionServer(t, func(conn net.Conn) {
		_, _ = io.WriteString(conn, `{"STATUS":[{"STATUS":"S"}],"VERSION":[{"Other":"1","API":"3.7"}]}`)
	})
	malformed := versionServer(t, func(conn net.Conn) { _, _ = io.WriteString(conn, "invalid JSON") })
	denied := versionServer(t, func(conn net.Conn) {
		_, _ = io.WriteString(conn, `{"STATUS":[{"STATUS":"E","Code":14,"Msg":"access denied"}]}`)
	})
	slow := versionServer(t, func(conn net.Conn) { _, _ = io.Copy(io.Discard, conn) })
	addresses := []string{success, unsupported, malformed, denied, slow, success}
	results, err := (Scanner{Timeout: 100 * time.Millisecond}).Scan(context.Background(), addresses)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 5 {
		t.Fatalf("result count = %d, want 5", len(results))
	}
	for index, result := range results {
		if result.Address != addresses[index] {
			t.Errorf("result %d address = %s, want %s", index, result.Address, addresses[index])
		}
		if index == 0 {
			if result.Miner == nil || result.Err != nil || result.Miner.Address() != success {
				t.Fatalf("successful result = %+v", result)
			}
		} else if result.Miner != nil || result.Err == nil {
			t.Fatalf("failed result = %+v", result)
		}
	}
	if successes.Load() != 1 {
		t.Fatalf("duplicate endpoint probed %d times", successes.Load())
	}
	if !errors.Is(results[1].Err, miner.ErrUnsupportedFirmware) {
		t.Fatalf("unsupported firmware error = %v", results[1].Err)
	}
	var apiErr *rpc.APIError
	if !errors.As(results[3].Err, &apiErr) || apiErr.Status.Code != 14 {
		t.Fatalf("denied error = %v", results[3].Err)
	}
	if !errors.Is(results[4].Err, context.DeadlineExceeded) {
		t.Fatalf("slow endpoint error = %v", results[4].Err)
	}
	// The discovered backend retains the scanner's timeout for subsequent calls.
	if _, err := results[0].Miner.Identify(context.Background()); err != nil {
		t.Fatalf("returned backend is unusable: %v", err)
	}
}

func TestScanConcurrency(t *testing.T) {
	const concurrency = 2
	var active, peak atomic.Int32
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	var addresses []string
	for range 8 {
		addresses = append(addresses, versionServer(t, func(conn net.Conn) {
			current := active.Add(1)
			for previous := peak.Load(); current > previous; previous = peak.Load() {
				if peak.CompareAndSwap(previous, current) {
					break
				}
			}
			started <- struct{}{}
			<-release
			// Stop counting before replying: after the reply, the client may
			// finish and start another probe before this handler returns.
			active.Add(-1)
			writeVersion(conn)
		}))
	}
	t.Cleanup(unblock)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		results, err := (Scanner{Concurrency: concurrency}).Scan(ctx, addresses)
		if err == nil {
			if len(results) != len(addresses) {
				t.Errorf("result count = %d, want %d", len(results), len(addresses))
			}
			for _, result := range results {
				if result.Err != nil {
					t.Errorf("probe failed: %v", result.Err)
				}
			}
		}
		done <- err
	}()
	for range concurrency {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("scanner did not start the configured number of concurrent probes")
		}
	}
	select {
	case <-started:
		t.Error("scanner exceeded the configured concurrency")
	case <-time.After(30 * time.Millisecond):
	}
	unblock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if peak.Load() != concurrency {
		t.Fatalf("peak concurrency = %d, want %d", peak.Load(), concurrency)
	}
}

func TestScanCancellationPreservesPartialResults(t *testing.T) {
	first := versionServer(t, writeVersion)
	started := make(chan struct{}, 1)
	second := versionServer(t, func(conn net.Conn) {
		started <- struct{}{}
		_, _ = io.Copy(io.Discard, conn)
	})
	var lastCalls atomic.Int32
	last := versionServer(t, func(conn net.Conn) {
		lastCalls.Add(1)
		writeVersion(conn)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		results []ScanResult
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		results, err := (Scanner{Concurrency: 1}).Scan(ctx, []string{first, second, last})
		done <- outcome{results, err}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("second probe did not start")
	}
	cancel()
	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("overall error = %v, want context.Canceled", got.err)
		}
		if len(got.results) != 2 || got.results[0].Address != first || got.results[0].Err != nil ||
			got.results[1].Address != second || !errors.Is(got.results[1].Err, context.Canceled) {
			t.Fatalf("partial results = %+v", got.results)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not interrupt the active probe")
	}
	if lastCalls.Load() != 0 {
		t.Fatal("scanner probed an endpoint after cancellation")
	}
}

type deadlineContext struct {
	context.Context
	deadline time.Time
}

func (ctx deadlineContext) Deadline() (time.Time, bool) { return ctx.deadline, true }

func TestScanReportsDeadlineBeforeContextTimer(t *testing.T) {
	address := versionServer(t, func(conn net.Conn) { _, _ = io.Copy(io.Discard, conn) })
	// Model the socket reaching the deadline before the context timer fires.
	ctx := deadlineContext{Context: context.Background(), deadline: time.Now().Add(150 * time.Millisecond)}
	results, err := (Scanner{}).Scan(ctx, []string{address})
	if len(results) != 1 || !errors.Is(results[0].Err, context.DeadlineExceeded) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("scan results = %+v, error = %v, want a timed-out probe and scan", results, err)
	}
}

func TestScanInvalidInputDoesNotProbe(t *testing.T) {
	var calls atomic.Int32
	address := versionServer(t, func(conn net.Conn) {
		calls.Add(1)
		writeVersion(conn)
	})
	for _, invalid := range []string{"", "127.0.0.1", ":4028", "host:0", "host:-1", "host:65536", "host:http", "host:", "::1:4028"} {
		t.Run(invalid, func(t *testing.T) {
			if _, err := (Scanner{}).Scan(context.Background(), []string{address, invalid}); err == nil {
				t.Fatal("invalid endpoint was accepted")
			}
		})
	}
	for _, scanner := range []Scanner{{Concurrency: -1}, {Timeout: -1}, {MaxHosts: -1}} {
		if _, err := scanner.Scan(context.Background(), []string{address}); err == nil {
			t.Fatalf("invalid scanner was accepted: %+v", scanner)
		}
		if _, err := scanner.ScanSubnet(context.Background(), "127.0.0.1/32"); err == nil {
			t.Fatalf("invalid subnet scanner was accepted: %+v", scanner)
		}
	}
	if _, err := (Scanner{MaxHosts: 1}).Scan(context.Background(), []string{address, "127.0.0.1:1"}); !errors.Is(err, ErrScanTooLarge) {
		t.Fatalf("host limit error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if results, err := (Scanner{}).Scan(ctx, []string{address}); len(results) != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled scan = %+v, %v", results, err)
	}
	if calls.Load() != 0 {
		t.Fatal("invalid or canceled scans performed network I/O")
	}
}

func TestScanEmptyAndDuplicateTargets(t *testing.T) {
	results, err := (Scanner{}).Scan(context.Background(), nil)
	if err != nil || results == nil || len(results) != 0 {
		t.Fatalf("empty scan = %+v, %v", results, err)
	}
	var calls atomic.Int32
	address := versionServer(t, func(conn net.Conn) {
		calls.Add(1)
		writeVersion(conn)
	})
	results, err = (Scanner{MaxHosts: 1}).Scan(context.Background(), []string{address, address})
	if err != nil || len(results) != 1 || calls.Load() != 1 {
		t.Fatalf("duplicate scan = %+v, %v, calls %d", results, err, calls.Load())
	}
}

func TestScanConnectionFailure(t *testing.T) {
	success := versionServer(t, writeVersion)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	unreachable := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	results, err := (Scanner{}).Scan(context.Background(), []string{unreachable, success})
	if err != nil || len(results) != 2 || results[0].Err == nil || results[0].Miner != nil ||
		results[1].Err != nil || results[1].Miner == nil {
		t.Fatalf("connection failure scan = %+v, %v", results, err)
	}
	var networkErr *net.OpError
	if !errors.As(results[0].Err, &networkErr) {
		t.Fatalf("connection error lost its type: %v", results[0].Err)
	}
}

func TestScanSubnet(t *testing.T) {
	address := versionServer(t, writeVersion)
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	results, err := (Scanner{Port: uint16(number)}).ScanSubnet(context.Background(), "127.0.0.1/32")
	if err != nil || len(results) != 1 || results[0].Address != address || results[0].Err != nil {
		t.Fatalf("subnet scan = %+v, %v", results, err)
	}
}

func TestScanIPv6(t *testing.T) {
	listener, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	address := serveVersions(t, listener, writeVersion)
	_, port, _ := net.SplitHostPort(address)
	number, _ := strconv.ParseUint(port, 10, 16)
	results, err := (Scanner{Port: uint16(number)}).ScanSubnet(context.Background(), "::1/128")
	if err != nil || len(results) != 1 || results[0].Address != address || results[0].Err != nil {
		t.Fatalf("IPv6 scan = %+v, %v", results, err)
	}
}

func TestSubnetAddresses(t *testing.T) {
	cases := []struct {
		cidr string
		want []string
	}{
		{"192.0.2.2/30", []string{"192.0.2.1:4028", "192.0.2.2:4028"}},
		{"192.0.2.1/31", []string{"192.0.2.0:4028", "192.0.2.1:4028"}},
		{"192.0.2.0/32", []string{"192.0.2.0:4028"}},
		{"255.255.255.255/32", []string{"255.255.255.255:4028"}},
		{"2001:db8::3/126", []string{"[2001:db8::]:4028", "[2001:db8::1]:4028", "[2001:db8::2]:4028", "[2001:db8::3]:4028"}},
		{"2001:db8::1/127", []string{"[2001:db8::]:4028", "[2001:db8::1]:4028"}},
		{"ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128", []string{"[ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff]:4028"}},
	}
	for _, tc := range cases {
		t.Run(tc.cidr, func(t *testing.T) {
			addresses, err := subnetAddresses(tc.cidr, rpc.DefaultPort, len(tc.want))
			if err != nil || !reflect.DeepEqual(addresses, tc.want) {
				t.Fatalf("addresses = %v, %v, want %v", addresses, err, tc.want)
			}
		})
	}
	for _, cidr := range []string{"", "192.0.2.1", "192.0.2.0/33", "fe80::1%eth0/128", "::ffff:192.0.2.0/120"} {
		if _, err := subnetAddresses(cidr, rpc.DefaultPort, DefaultMaxHosts); err == nil {
			t.Errorf("invalid CIDR accepted: %q", cidr)
		}
	}
	for _, cidr := range []string{"0.0.0.0/0", "192.0.2.0/24", "::/0", "2001:db8::/64", "2001:db8::/65"} {
		if _, err := (Scanner{MaxHosts: 2}).ScanSubnet(context.Background(), cidr); !errors.Is(err, ErrScanTooLarge) {
			t.Errorf("oversized CIDR %s: error = %v", cidr, err)
		}
	}
}
