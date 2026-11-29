package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mohrezfadaei/goasic/data"
	"github.com/mohrezfadaei/goasic/device"
	"github.com/mohrezfadaei/goasic/rpc"
)

const testVersion = `{"STATUS":[{"STATUS":"S"}],"VERSION":[{"CGMiner":"4.11.1","API":"3.7"}]}`

func testMiner(t *testing.T, replies map[string]string) (string, <-chan rpc.Request) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan rpc.Request, 16)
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
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
				var request rpc.Request
				if err := json.NewDecoder(conn).Decode(&request); err != nil {
					t.Errorf("decode request: %v", err)
					return
				}
				requests <- request
				payload, ok := replies[request.Command]
				if !ok {
					t.Errorf("unexpected command %q", request.Command)
					return
				}
				if payload == "" {
					_, _ = io.Copy(io.Discard, conn)
					return
				}
				_, _ = io.WriteString(conn, payload+"\x00")
			})
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
		connections.Wait()
	})
	return listener.Addr().String(), requests
}

func TestQueryCommands(t *testing.T) {
	address, requests := testMiner(t, map[string]string{
		"version": testVersion,
		"summary": `{"STATUS":[{"STATUS":"S"}],"SUMMARY":[{"MHS av":1.25,"Accepted":9007199254740993,"Hardware Errors":0}]}`,
		"pools":   `{"STATUS":[{"STATUS":"S"}],"POOLS":[{"POOL":2,"User":"worker.1","URL":"stratum+tcp://pool.example:3333","Accepted":0}]}`,
	})
	for _, command := range []string{"identify", "summary", "pools"} {
		t.Run(command, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(context.Background(), []string{command, address}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
				t.Fatalf("code = %d, stderr = %s", code, stderr.String())
			}
			switch command {
			case "identify":
				var identity device.Identity
				if err := json.Unmarshal(stdout.Bytes(), &identity); err != nil || identity.Firmware != "CGMiner" || identity.Version != "4.11.1" {
					t.Fatalf("identity = %+v, %v", identity, err)
				}
			case "summary":
				var summary data.Summary
				if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil || summary.AverageHashrateHPS == nil || *summary.AverageHashrateHPS != 1250000 ||
					summary.AcceptedShares == nil || *summary.AcceptedShares != 9007199254740993 || summary.UptimeSeconds != nil ||
					summary.HardwareErrors == nil || *summary.HardwareErrors != 0 {
					t.Fatalf("summary = %s, %v", stdout.String(), err)
				}
			case "pools":
				var pools []data.Pool
				if err := json.Unmarshal(stdout.Bytes(), &pools); err != nil || len(pools) != 1 || pools[0].ID != 2 || pools[0].User != "worker.1" {
					t.Fatalf("pools = %s, %v", stdout.String(), err)
				}
			}
			want := command
			if command == "identify" {
				want = "version"
			}
			if request := <-requests; request.Command != want || request.Parameter != "" {
				t.Fatalf("request = %+v, want command %s", request, want)
			}
		})
	}
}

func TestUsageAndHelp(t *testing.T) {
	for _, args := range [][]string{{"-help"}, {"help"}, {"identify", "-help"}, {"summary", "-help"}, {"pools", "-help"}, {"scan", "-help"}} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), args, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String()+stderr.String(), "Usage:") {
			t.Errorf("help %v: code %d, output %s%s", args, code, stdout.String(), stderr.String())
		}
	}
	for _, args := range [][]string{
		nil, {"unknown"}, {"help", "summary"}, {"summary"}, {"summary", "a:1", "b:1"},
		{"summary", "-unknown"}, {"summary", "-timeout", "bad", "a:1"},
		{"summary", "-timeout", "0", "a:1"}, {"summary", "-timeout", "-1s", "a:1"},
		{"summary", "127.0.0.1"}, {"summary", ":4028"}, {"summary", "host:65536"}, {"summary", "host:http"},
		{"summary", "127.0.0.1:4028", "-timeout", "1s"},
		{"scan"}, {"scan", "-cidr", ""}, {"scan", "-cidr", "127.0.0.1/32", "127.0.0.1:4028"},
		{"scan", "-port", "4029", "127.0.0.1:4028"}, {"scan", "-cidr", "invalid"},
		{"scan", "-cidr", "192.0.2.0/24", "-max-hosts", "2"}, {"scan", "127.0.0.1"},
		{"scan", "-concurrency", "0", "a:1"}, {"scan", "-max-hosts", "-1", "a:1"},
		{"scan", "-deadline", "-1s", "a:1"}, {"scan", "-timeout", "0", "a:1"},
		{"scan", "-port", "65536", "-cidr", "127.0.0.1/32"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), args, &stdout, &stderr); code != 2 || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Errorf("invalid args %v: code %d, stdout %s, stderr %s", args, code, stdout.String(), stderr.String())
		}
	}
}

func TestQueryErrors(t *testing.T) {
	address, _ := testMiner(t, map[string]string{
		"summary": `{"STATUS":[{"STATUS":"E","Code":14,"Msg":"access denied"}]}`,
		"version": `{"STATUS":[{"STATUS":"S"}],"VERSION":[{"Other":"1","API":"3.7"}]}`,
		"pools":   "",
	})
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"summary", address}, "access denied"},
		{[]string{"identify", address}, "unsupported firmware"},
		{[]string{"pools", "-timeout", "30ms", address}, "deadline exceeded"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), tc.args, &stdout, &stderr); code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("query %v: code %d, stdout %s, stderr %s", tc.args, code, stdout.String(), stderr.String())
		}
	}
}

func TestScanCommands(t *testing.T) {
	address, _ := testMiner(t, map[string]string{"version": testVersion})
	unsupported, _ := testMiner(t, map[string]string{
		"version": `{"STATUS":[{"STATUS":"S"}],"VERSION":[{"Other":"1","API":"3.7"}]}`,
	})
	slow, _ := testMiner(t, map[string]string{"version": ""})
	var stdout, stderr bytes.Buffer
	args := []string{"scan", "-timeout", "200ms", address, unsupported, slow, address}
	if code := run(context.Background(), args, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	var report scanReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if !report.Complete || len(report.Results) != 3 || report.Results[0].Address != address || !report.Results[0].Detected || report.Results[0].Error != "" ||
		report.Results[1].Address != unsupported || report.Results[1].Detected || !strings.Contains(report.Results[1].Error, "unsupported firmware") ||
		report.Results[2].Address != slow || report.Results[2].Detected || !strings.Contains(report.Results[2].Error, "deadline exceeded") {
		t.Fatalf("scan report = %s", stdout.String())
	}
	_, port, _ := net.SplitHostPort(address)
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"scan", "-cidr", "127.0.0.1/32", "-port", port}, &stdout, &stderr); code != 0 {
		t.Fatalf("subnet scan code = %d, stderr = %s", code, stderr.String())
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || len(report.Results) != 1 || !report.Results[0].Detected {
		t.Fatalf("subnet report = %s, %v", stdout.String(), err)
	}
}

func TestScanCancellation(t *testing.T) {
	address, _ := testMiner(t, map[string]string{"version": testVersion})
	slow, requests := testMiner(t, map[string]string{"version": ""})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"scan", "-concurrency", "1", address, slow, "127.0.0.1:1"}, &stdout, &stderr)
	}()
	select {
	case <-requests:
	case <-time.After(time.Second):
		t.Fatal("stalled probe did not start")
	}
	cancel()
	select {
	case code := <-done:
		if code != 130 || !strings.Contains(stderr.String(), "context canceled") {
			t.Fatalf("cancelled scan code = %d, stderr = %s", code, stderr.String())
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not stop the CLI")
	}
	var report scanReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || report.Complete || len(report.Results) != 2 ||
		!report.Results[0].Detected || report.Results[1].Detected || !strings.Contains(report.Results[1].Error, "context canceled") {
		t.Fatalf("partial report = %s, %v", stdout.String(), err)
	}
}

func TestScanDeadline(t *testing.T) {
	address, _ := testMiner(t, map[string]string{"version": ""})
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"scan", "-deadline", "30ms", address}, &stdout, &stderr)
	var report scanReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || code != 1 || report.Complete || len(report.Results) != 1 || !strings.Contains(stderr.String(), "deadline exceeded") {
		t.Fatalf("deadline code = %d, stdout = %s, stderr = %s, error = %v", code, stdout.String(), stderr.String(), err)
	}
}

func TestCancelledBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, command := range []string{"identify", "summary", "pools", "scan"} {
		var stdout, stderr bytes.Buffer
		if code := run(ctx, []string{command, "127.0.0.1:4028"}, &stdout, &stderr); code != 130 {
			t.Fatalf("cancelled %s code = %d, stderr = %s", command, code, stderr.String())
		}
		if command == "scan" && !strings.Contains(stdout.String(), `"results": []`) {
			t.Fatalf("cancelled scan omitted empty partial report: %s", stdout.String())
		}
	}
}

type failedWriter struct{}

func (failedWriter) Write([]byte) (int, error) { return 0, errors.New("output closed") }

func TestOutputFailure(t *testing.T) {
	address, _ := testMiner(t, map[string]string{"version": testVersion})
	for _, args := range [][]string{{"help"}, {"identify", address}, {"scan", address}} {
		var stderr bytes.Buffer
		if code := run(context.Background(), args, failedWriter{}, &stderr); code != 1 || !strings.Contains(stderr.String(), "output closed") {
			t.Errorf("output failure %v: code %d, stderr %s", args, code, stderr.String())
		}
	}
}

func TestSimulatorFirmwareCommands(t *testing.T) {
	load := func(name string) string {
		t.Helper()
		content, err := os.ReadFile("../../miner/testdata/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
	for _, tc := range []struct {
		firmware string
		rate     float64
		replies  map[string]string
	}{
		{"BMMiner", 102e12, map[string]string{"version": load("bmminer-version"), "summary": load("bmminer-summary")}},
		{"BTMiner", 84e12, map[string]string{
			"version": load("whatsminer-unsupported"), "summary": load("whatsminer-unsupported"),
			"get_version": load("whatsminer-version"), "devdetails": load("whatsminer-devdetails"),
			"devs": load("whatsminer-devs"),
		}},
	} {
		t.Run(tc.firmware, func(t *testing.T) {
			address, _ := testMiner(t, tc.replies)
			for _, command := range []string{"identify", "summary", "scan", "watch"} {
				args := []string{command, address}
				if command == "watch" {
					args = []string{"watch", "-count", "1", address}
				}
				var stdout, stderr bytes.Buffer
				if code := run(context.Background(), args, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
					t.Fatalf("%s: code %d, stderr %s", command, code, stderr.String())
				}
				switch command {
				case "identify":
					var identity device.Identity
					if err := json.Unmarshal(stdout.Bytes(), &identity); err != nil || identity.Firmware != tc.firmware {
						t.Fatalf("identity = %s, %v", stdout.String(), err)
					}
				case "summary":
					var summary data.Summary
					if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil || summary.AverageHashrateHPS == nil || *summary.AverageHashrateHPS != tc.rate {
						t.Fatalf("summary = %s, %v", stdout.String(), err)
					}
				case "scan":
					var report scanReport
					if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || !report.Complete || len(report.Results) != 1 || !report.Results[0].Detected {
						t.Fatalf("scan = %s, %v", stdout.String(), err)
					}
				case "watch":
					records := watchRecords(t, stdout.Bytes())
					if len(records) != 1 || records[0].Summary == nil || records[0].Summary.AverageHashrateHPS == nil || *records[0].Summary.AverageHashrateHPS != tc.rate {
						t.Fatalf("watch = %s", stdout.String())
					}
				}
			}
		})
	}
}
