package miner_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/mohrezfadaei/goasic/device"
	"github.com/mohrezfadaei/goasic/factory"
	"github.com/mohrezfadaei/goasic/miner"
	"github.com/mohrezfadaei/goasic/rpc"
)

// fakeMiner accepts fresh connections so tests exercise the real RPC transport.
// An empty reply stalls until the client closes the connection.
func fakeMiner(t *testing.T, replies map[string]string) (string, <-chan rpc.Request) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan rpc.Request, 128)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
				var request rpc.Request
				if err := json.NewDecoder(conn).Decode(&request); err != nil {
					t.Errorf("decode request: %v", err)
					return
				}
				requests <- request
				payload, ok := replies[request.Command]
				if !ok {
					t.Errorf("unexpected command: %q", request.Command)
					return
				}
				if payload == "" {
					_, _ = io.Copy(io.Discard, conn)
					return
				}
				_, _ = io.WriteString(conn, payload+"\x00")
			}()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return listener.Addr().String(), requests
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestMonitoring(t *testing.T) {
	address, requests := fakeMiner(t, map[string]string{
		"version": fixture(t, "version"),
		"summary": fixture(t, "summary"),
		"pools":   fixture(t, "pools"),
	})
	backend, err := factory.Detect(context.Background(), address)
	if err != nil {
		t.Fatal(err)
	}
	if backend.Address() != address {
		t.Fatalf("address = %q, want %q", backend.Address(), address)
	}
	identity, err := backend.Identify(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wantIdentity := device.Identity{Firmware: "CGMiner", Version: "4.11.1", APIVersion: "3.7"}
	if identity != wantIdentity {
		t.Fatalf("identity = %+v, want %+v", identity, wantIdentity)
	}
	summary, err := backend.Summary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if summary.UptimeSeconds == nil || *summary.UptimeSeconds != 3600 ||
		summary.AverageHashrateHPS == nil || *summary.AverageHashrateHPS != 13500000250000 ||
		summary.AcceptedShares == nil || *summary.AcceptedShares != 9007199254740993 ||
		summary.RejectedShares == nil || *summary.RejectedShares != 2 ||
		summary.HardwareErrors == nil || *summary.HardwareErrors != 0 {
		t.Fatalf("incorrect normalized summary: %+v", summary)
	}
	pools, err := backend.Pools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(pools) != 2 || pools[0].ID != 0 || pools[1].ID != 2 ||
		pools[0].URL != "stratum+tcp://pool.example:3333" || pools[0].User != "worker.1" ||
		pools[0].Status != "Alive" || pools[1].Status != "Disabled" ||
		pools[0].AcceptedShares == nil || *pools[0].AcceptedShares != 9007199254740993 ||
		pools[1].Priority == nil || *pools[1].Priority != 1 {
		t.Fatalf("incorrect normalized pools: %+v", pools)
	}
	var commands []string
	for range 4 {
		request := <-requests
		if request.Parameter != "" {
			t.Fatalf("unexpected command parameter: %q", request.Parameter)
		}
		commands = append(commands, request.Command)
	}
	if !reflect.DeepEqual(commands, []string{"version", "version", "summary", "pools"}) {
		t.Fatalf("commands = %v", commands)
	}
}

func TestSummaryMissingAndZeroMetrics(t *testing.T) {
	address, _ := fakeMiner(t, map[string]string{
		"summary": `{"STATUS":[{"STATUS":"S"}],"SUMMARY":[{"Accepted":0}]}`,
	})
	backend := miner.NewCGMiner(rpc.Client{Address: address})
	summary, err := backend.Summary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if summary.AcceptedShares == nil || *summary.AcceptedShares != 0 ||
		summary.UptimeSeconds != nil || summary.AverageHashrateHPS != nil ||
		summary.RejectedShares != nil || summary.HardwareErrors != nil {
		t.Fatalf("missing and zero metrics were conflated: %+v", summary)
	}
	encoded, err := json.Marshal(summary)
	if err != nil || string(encoded) != `{"accepted_shares":0}` {
		t.Fatalf("encoded summary = %s, %v", encoded, err)
	}
}

func TestInvalidMonitoringReplies(t *testing.T) {
	cases := []struct {
		name, command, section string
	}{
		{"empty summary", "summary", `"SUMMARY":[]`},
		{"null summary", "summary", `"SUMMARY":null`},
		{"multiple summaries", "summary", `"SUMMARY":[{"Accepted":1},{"Accepted":2}]`},
		{"unknown metrics", "summary", `"SUMMARY":[{"VendorMetric":1}]`},
		{"negative shares", "summary", `"SUMMARY":[{"Accepted":-1}]`},
		{"fractional shares", "summary", `"SUMMARY":[{"Accepted":1.5}]`},
		{"overflowing counter", "summary", `"SUMMARY":[{"Accepted":18446744073709551616}]`},
		{"negative hashrate", "summary", `"SUMMARY":[{"MHS av":-1}]`},
		{"overflowing hashrate", "summary", `"SUMMARY":[{"MHS av":1e308}]`},
		{"string metric", "summary", `"SUMMARY":[{"MHS av":"12"}]`},
		{"missing summary", "summary", `"OTHER":[]`},
		{"null pools", "pools", `"POOLS":null`},
		{"missing pool ID", "pools", `"POOLS":[{"URL":"pool.example"}]`},
		{"duplicate pool ID", "pools", `"POOLS":[{"POOL":0},{"POOL":0}]`},
		{"negative pool ID", "pools", `"POOLS":[{"POOL":-1}]`},
		{"negative pool shares", "pools", `"POOLS":[{"POOL":0,"Accepted":-1}]`},
		{"empty version", "version", `"VERSION":[]`},
		{"missing API version", "version", `"VERSION":[{"CGMiner":"4.11.1"}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			address, _ := fakeMiner(t, map[string]string{
				tc.command: `{"STATUS":[{"STATUS":"S"}],` + tc.section + `}`,
			})
			backend := miner.NewCGMiner(rpc.Client{Address: address})
			err := query(backend, context.Background(), tc.command)
			if !errors.Is(err, miner.ErrInvalidResponse) {
				t.Fatalf("error = %v, want ErrInvalidResponse", err)
			}
		})
	}
}

func TestMonitoringStatuses(t *testing.T) {
	for _, command := range []string{"summary", "pools", "version"} {
		t.Run(command, func(t *testing.T) {
			address, _ := fakeMiner(t, map[string]string{
				command: `{"STATUS":[{"STATUS":"E","Code":14,"Msg":"access denied"}]}`,
			})
			backend := miner.NewCGMiner(rpc.Client{Address: address})
			var apiErr *rpc.APIError
			if err := query(backend, context.Background(), command); !errors.As(err, &apiErr) || apiErr.Status.Code != 14 {
				t.Fatalf("error = %v, want APIError with code 14", err)
			}
		})
	}
	for _, status := range []string{`null`, `[]`, `[{"STATUS":"unexpected"}]`} {
		address, _ := fakeMiner(t, map[string]string{
			"summary": `{"STATUS":` + status + `,"SUMMARY":[{"Accepted":1}]}`,
		})
		backend := miner.NewCGMiner(rpc.Client{Address: address})
		if err := query(backend, context.Background(), "summary"); !errors.Is(err, miner.ErrInvalidResponse) {
			t.Fatalf("status %s: error = %v, want ErrInvalidResponse", status, err)
		}
	}
}

func TestMalformedRPCReplies(t *testing.T) {
	for _, payload := range []string{
		`{"STATUS":`,
		`null`,
		`{"STATUS":[{"STATUS":"S","Code":"bad"}],"SUMMARY":[{"Accepted":1}]}`,
		`{"STATUS":"S","Code":"bad","SUMMARY":[{"Accepted":1}]}`,
	} {
		address, _ := fakeMiner(t, map[string]string{"summary": payload})
		backend := miner.NewCGMiner(rpc.Client{Address: address})
		if err := query(backend, t.Context(), "summary"); !errors.Is(err, miner.ErrInvalidResponse) || !errors.Is(err, rpc.ErrInvalidResponse) {
			t.Errorf("reply %s: error = %v, want both malformed reply sentinels", payload, err)
		}
	}
}

func TestPoolsEmpty(t *testing.T) {
	address, _ := fakeMiner(t, map[string]string{
		"pools": `{"STATUS":[{"STATUS":"S"}],"POOLS":[]}`,
	})
	pools, err := miner.NewCGMiner(rpc.Client{Address: address}).Pools(context.Background())
	if err != nil || pools == nil || len(pools) != 0 {
		t.Fatalf("empty pools = %v, %v", pools, err)
	}
}

func TestDetectUnsupported(t *testing.T) {
	address, _ := fakeMiner(t, map[string]string{
		"version": `{"STATUS":[{"STATUS":"S"}],"VERSION":[{"OtherFirmware":"1.0","API":"3.7"}]}`,
	})
	backend, err := factory.Detect(context.Background(), address)
	if backend != nil || !errors.Is(err, miner.ErrUnsupportedFirmware) {
		t.Fatalf("detect = %v, %v, want unsupported firmware", backend, err)
	}
}

func TestMonitoringCancellation(t *testing.T) {
	for _, command := range []string{"version", "summary", "pools"} {
		t.Run(command, func(t *testing.T) {
			address, _ := fakeMiner(t, map[string]string{command: ""})
			backend := miner.NewCGMiner(rpc.Client{Address: address, Timeout: 50 * time.Millisecond})
			if err := query(backend, context.Background(), command); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("error = %v, want context deadline", err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if err := query(backend, ctx, command); !errors.Is(err, context.Canceled) {
				t.Fatalf("error = %v, want context cancellation", err)
			}
		})
	}
}

func TestConcurrentMonitoring(t *testing.T) {
	address, _ := fakeMiner(t, map[string]string{"summary": fixture(t, "summary")})
	client := rpc.Client{Address: address}
	backend := miner.NewCGMiner(client)
	client.Address = "invalid-address" // Construction must copy the configuration.
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			summary, err := backend.Summary(context.Background())
			if err != nil || summary.AcceptedShares == nil {
				t.Errorf("concurrent summary = %+v, %v", summary, err)
			}
		})
	}
	group.Wait()
}

func query(backend *miner.CGMiner, ctx context.Context, command string) error {
	switch command {
	case "version":
		_, err := backend.Identify(ctx)
		return err
	case "summary":
		_, err := backend.Summary(ctx)
		return err
	default:
		_, err := backend.Pools(ctx)
		return err
	}
}
