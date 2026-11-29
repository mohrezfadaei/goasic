package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const testSummary = `{"STATUS":[{"STATUS":"S"}],"SUMMARY":[{"Accepted":9007199254740993,"MHS av":1.25,"Hardware Errors":0}]}`

func watchRecords(t *testing.T, output []byte) []watchRecord {
	t.Helper()
	var records []watchRecord
	for _, line := range bytes.Split(bytes.TrimSpace(output), []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		var record watchRecord
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatalf("output is not JSON Lines: %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

func TestWatchFiniteSamples(t *testing.T) {
	address, requests := testMiner(t, map[string]string{"summary": testSummary})
	var stdout, stderr bytes.Buffer
	before := time.Now()
	code := run(context.Background(), []string{"watch", "-interval", "1ms", "-count", "3", address}, &stdout, &stderr)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("code = %d, stderr = %s", code, stderr.String())
	}
	records := watchRecords(t, stdout.Bytes())
	if len(records) != 3 {
		t.Fatalf("record count = %d, want 3", len(records))
	}
	for _, record := range records {
		if record.Address != address || record.ObservedAt.IsZero() || record.ObservedAt.Before(before) || record.Error != "" ||
			record.Summary == nil || record.Summary.AcceptedShares == nil || *record.Summary.AcceptedShares != 9007199254740993 ||
			record.Summary.AverageHashrateHPS == nil || *record.Summary.AverageHashrateHPS != 1250000 ||
			record.Summary.HardwareErrors == nil || *record.Summary.HardwareErrors != 0 {
			t.Fatalf("unexpected record: %+v", record)
		}
		if request := <-requests; request.Command != "summary" {
			t.Fatalf("unexpected watch request: %+v", request)
		}
	}
}

func TestWatchErrorsAreSamples(t *testing.T) {
	for _, payload := range []string{`{"STATUS":[{"STATUS":"E","Msg":"access denied"}]}`, ""} {
		address, _ := testMiner(t, map[string]string{"summary": payload})
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), []string{"watch", "-count", "2", "-interval", "1ms", "-timeout", "30ms", address}, &stdout, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), "monitoring samples failed") {
			t.Fatalf("failed watch code = %d, stderr = %s", code, stderr.String())
		}
		records := watchRecords(t, stdout.Bytes())
		if len(records) != 2 {
			t.Fatalf("error sample count = %d, want 2", len(records))
		}
		for _, record := range records {
			if record.Error == "" || record.Summary != nil {
				t.Fatalf("error presented as valid metrics: %+v", record)
			}
		}
	}
}

func TestWatchCancelsActiveRequest(t *testing.T) {
	address, requests := testMiner(t, map[string]string{"summary": ""})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"watch", address}, &stdout, &stderr) }()
	select {
	case <-requests:
	case <-time.After(time.Second):
		t.Fatal("watch did not start query")
	}
	cancel()
	select {
	case code := <-done:
		if code != 130 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "context canceled") {
			t.Fatalf("cancelled watch: code %d, stdout %s, stderr %s", code, stdout.String(), stderr.String())
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not stop watch")
	}
}

func TestWatchDeadlineDuringInterval(t *testing.T) {
	address, _ := testMiner(t, map[string]string{"summary": testSummary})
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"watch", "-deadline", "500ms", "-interval", "1h", address}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "deadline exceeded") || len(watchRecords(t, stdout.Bytes())) != 1 {
		t.Fatalf("deadline watch: code %d, stdout %s, stderr %s", code, stdout.String(), stderr.String())
	}
}

type blockedWatchWriter struct {
	started chan struct{}
	release chan struct{}
}

func (w blockedWatchWriter) Write(p []byte) (int, error) {
	close(w.started)
	<-w.release
	return len(p), nil
}

func TestWatchStopsWhileOutputIsBlocked(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{"deadline", []string{"-deadline", "500ms"}, 1},
		{"cancellation", nil, 130},
	} {
		t.Run(tc.name, func(t *testing.T) {
			address, _ := testMiner(t, map[string]string{"summary": testSummary})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			writer := blockedWatchWriter{make(chan struct{}), make(chan struct{})}
			defer close(writer.release)
			var stderr bytes.Buffer
			args := append([]string{"watch", "-count", "1"}, tc.args...)
			args = append(args, address)
			done := make(chan int, 1)
			go func() { done <- run(ctx, args, writer, &stderr) }()
			select {
			case <-writer.started:
			case <-time.After(2 * time.Second):
				t.Fatal("watch did not start writing")
			}
			if tc.code == 130 {
				cancel()
			}
			select {
			case code := <-done:
				if code != tc.code {
					t.Fatalf("code = %d, want %d, stderr = %s", code, tc.code, &stderr)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("watch waited for a blocked write")
			}
		})
	}
}

func TestWatchUsageAndOutputFailure(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"watch", "-help"}, &stdout, &stderr); code != 0 || !strings.Contains(stderr.String(), "interval") {
		t.Fatalf("watch help: code %d, stderr %s", code, stderr.String())
	}
	for _, args := range [][]string{
		{"watch"}, {"watch", "invalid"}, {"watch", "a:1", "b:1"},
		{"watch", "-interval", "0", "a:1"}, {"watch", "-interval", "-1s", "a:1"},
		{"watch", "-count", "-1", "a:1"}, {"watch", "-timeout", "0", "a:1"},
		{"watch", "-deadline", "-1s", "a:1"}, {"watch", "-unknown", "a:1"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := run(context.Background(), args, &stdout, &stderr); code != 2 || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Errorf("invalid args %v: code %d, stdout %s, stderr %s", args, code, stdout.String(), stderr.String())
		}
	}
	address, _ := testMiner(t, map[string]string{"summary": testSummary})
	stderr.Reset()
	if code := run(context.Background(), []string{"watch", "-count", "1", address}, failedWriter{}, &stderr); code != 1 || !strings.Contains(stderr.String(), "output closed") {
		t.Fatalf("watch output failure: code %d, stderr %s", code, stderr.String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stdout.Reset()
	stderr.Reset()
	if code := run(ctx, []string{"watch", address}, &stdout, &stderr); code != 130 || stdout.Len() != 0 {
		t.Fatalf("pre-cancelled watch: code %d, stdout %s, stderr %s", code, stdout.String(), stderr.String())
	}
}
