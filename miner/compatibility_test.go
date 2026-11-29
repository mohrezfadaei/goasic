package miner_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mohrezfadaei/goasic/device"
	"github.com/mohrezfadaei/goasic/factory"
	"github.com/mohrezfadaei/goasic/miner"
	"github.com/mohrezfadaei/goasic/rpc"
)

func TestBMMinerMonitoring(t *testing.T) {
	address, _ := fakeMiner(t, map[string]string{
		"version": fixture(t, "bmminer-version"),
		"summary": fixture(t, "bmminer-summary"),
	})
	backend, err := factory.Detect(context.Background(), address)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := backend.Identify(context.Background())
	if err != nil || identity != (device.Identity{Firmware: "BMMiner", Version: "1.0.0", APIVersion: "3.1", Make: "Bitmain", Model: "S19j Pro"}) {
		t.Fatalf("BMMiner identity = %+v, %v", identity, err)
	}
	summary, err := backend.Summary(context.Background())
	if err != nil || summary.AverageHashrateHPS == nil || *summary.AverageHashrateHPS != 102e12 ||
		summary.AcceptedShares == nil || *summary.AcceptedShares != 1000 {
		t.Fatalf("BMMiner summary = %+v, %v", summary, err)
	}
}

func TestHashrateUnits(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		want         float64
		invalid      bool
	}{
		{"megahashes", `"MHS av":102000000`, 102e12, false},
		{"gigahashes", `"GHS av":102000`, 102e12, false},
		{"terahashes", `"THS av":102`, 102e12, false},
		{"stopped", `"GHS av":0`, 0, false},
		{"consistent units", `"GHS av":102000,"MHS av":102000000`, 102e12, false},
		{"conflicting units", `"GHS av":102000,"MHS av":1`, 0, true},
		{"negative", `"GHS av":-1`, 0, true},
		{"overflow", `"THS av":1e308`, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			address, _ := fakeMiner(t, map[string]string{
				"summary": `{"STATUS":[{"STATUS":"S"}],"SUMMARY":[{` + tc.fields + `}]}`,
			})
			summary, err := miner.NewCGMiner(rpc.Client{Address: address}).Summary(context.Background())
			if tc.invalid {
				if !errors.Is(err, miner.ErrInvalidResponse) {
					t.Fatalf("error = %v, want ErrInvalidResponse", err)
				}
			} else if err != nil || summary.AverageHashrateHPS == nil || *summary.AverageHashrateHPS != tc.want {
				t.Fatalf("summary = %+v, %v, want hashrate %g", summary, err, tc.want)
			}
		})
	}
}

func TestWhatsminerMonitoringAndDetection(t *testing.T) {
	address, requests := fakeMiner(t, map[string]string{
		"version":     fixture(t, "whatsminer-unsupported"),
		"summary":     fixture(t, "whatsminer-unsupported"),
		"get_version": fixture(t, "whatsminer-version"),
		"devdetails":  fixture(t, "whatsminer-devdetails"),
		"devs":        fixture(t, "whatsminer-devs"),
		"pools":       fixture(t, "pools"),
	})
	backend, err := factory.Detect(context.Background(), address)
	if err != nil {
		t.Fatal(err)
	}
	if backend.Address() != address {
		t.Fatal("backend lost endpoint")
	}
	identity, err := backend.Identify(context.Background())
	if err != nil || identity != (device.Identity{Firmware: "BTMiner", Version: "20230925.13.REL", APIVersion: "1.4", Make: "MicroBT", Model: "M30SVG10"}) {
		t.Fatalf("Whatsminer identity = %+v, %v", identity, err)
	}
	summary, err := backend.Summary(context.Background())
	if err != nil || summary.AverageHashrateHPS == nil || *summary.AverageHashrateHPS != 84e12 ||
		summary.UptimeSeconds == nil || *summary.UptimeSeconds != 10000 ||
		summary.AcceptedShares == nil || *summary.AcceptedShares != 30000 ||
		summary.RejectedShares == nil || *summary.RejectedShares != 300 ||
		summary.HardwareErrors == nil || *summary.HardwareErrors != 300 {
		t.Fatalf("Whatsminer summary = %+v, %v", summary, err)
	}
	pools, err := backend.Pools(context.Background())
	if err != nil || len(pools) != 2 {
		t.Fatalf("Whatsminer pools = %+v, %v", pools, err)
	}
	for _, want := range []string{"version", "get_version", "devdetails", "version", "get_version", "devdetails", "summary", "devs", "pools"} {
		if request := <-requests; request.Command != want {
			t.Fatalf("request = %s, want %s", request.Command, want)
		}
	}
}

func TestWhatsminerPartialMetrics(t *testing.T) {
	address, _ := fakeMiner(t, map[string]string{
		"devs": `{"STATUS":[{"STATUS":"S"}],"DEVS":[{"ASC":0,"MHS av":1,"Accepted":0,"Device Elapsed":100},{"ASC":1,"Accepted":0,"Device Elapsed":90}]}`,
	})
	summary, err := miner.NewWhatsminer(rpc.Client{Address: address}).Summary(context.Background())
	if err != nil || summary.AverageHashrateHPS != nil || summary.RejectedShares != nil || summary.HardwareErrors != nil ||
		summary.AcceptedShares == nil || *summary.AcceptedShares != 0 || summary.UptimeSeconds == nil || *summary.UptimeSeconds != 90 {
		t.Fatalf("partial totals = %+v, %v", summary, err)
	}
}

func TestWhatsminerCounterPrecision(t *testing.T) {
	address, _ := fakeMiner(t, map[string]string{
		"devs": `{"STATUS":[{"STATUS":"S"}],"DEVS":[{"ASC":0,"Accepted":9007199254740993},{"ASC":1,"Accepted":9007199254740993}]}`,
	})
	summary, err := miner.NewWhatsminer(rpc.Client{Address: address}).Summary(context.Background())
	if err != nil || summary.AcceptedShares == nil || *summary.AcceptedShares != 18014398509481986 {
		t.Fatalf("counter precision lost: %+v, %v", summary, err)
	}
}

func TestWhatsminerPartialTotalsIgnoreBoardOrder(t *testing.T) {
	first := `{"ASC":0,"Accepted":18446744073709551615,"MHS av":9e301}`
	second := `{"ASC":1,"Accepted":1,"MHS av":9e301}`
	partial := `{"ASC":2,"Rejected":0}`
	for _, boards := range [][]string{{first, second, partial}, {first, partial, second}, {partial, first, second}} {
		payload := `{"STATUS":[{"STATUS":"S"}],"DEVS":[` + strings.Join(boards, ",") + `]}`
		address, _ := fakeMiner(t, map[string]string{"devs": payload})
		summary, err := miner.NewWhatsminer(rpc.Client{Address: address}).Summary(t.Context())
		if err != nil || summary.AcceptedShares != nil || summary.AverageHashrateHPS != nil {
			t.Errorf("reply %s: summary = %+v, error = %v, want unknown aggregates", payload, summary, err)
		}
	}
}

func TestHardwareIdentityFields(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		want         device.Identity
	}{
		{"antminer type", `"Type":"Antminer S19 XP"`, device.Identity{Make: "Bitmain", Model: "S19 XP"}},
		{"other type", `"Type":"AvalonMiner 1246"`, device.Identity{Model: "AvalonMiner 1246"}},
		{"model and network", `"Model":"S9","mac":" 02:00:00:00:00:01 ","Hostname":"miner-01"`, device.Identity{Model: "S9", MAC: "02:00:00:00:00:01", Hostname: "miner-01"}},
		{"non-string fields ignored", `"Type":7,"MAC":null,"Hostname":["x"]`, device.Identity{}},
		{"blank prefix", `"Type":"Antminer  "`, device.Identity{Model: "Antminer"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			address, _ := fakeMiner(t, map[string]string{"version": `{"STATUS":[{"STATUS":"S"}],"VERSION":[{"CGMiner":"4.11.1","API":"3.7",` + tc.fields + `}]}`})
			identity, err := miner.NewCGMiner(rpc.Client{Address: address}).Identify(t.Context())
			tc.want.Firmware, tc.want.Version, tc.want.APIVersion = "CGMiner", "4.11.1", "3.7"
			if err != nil || identity != tc.want {
				t.Fatalf("identity = %+v, %v, want %+v", identity, err, tc.want)
			}
		})
	}
}

func TestWhatsminerIdentityWithoutDevdetails(t *testing.T) {
	for _, devdetails := range []string{
		`{"STATUS":"E","Code":14,"Msg":"invalid cmd","Description":"whatsminer v1.4"}`,
		`{"STATUS":"S","Msg":"Device Details","DEVDETAILS":[]}`,
		`not json`,
	} {
		address, _ := fakeMiner(t, map[string]string{"get_version": fixture(t, "whatsminer-version"), "devdetails": devdetails})
		identity, err := miner.NewWhatsminer(rpc.Client{Address: address}).Identify(t.Context())
		want := device.Identity{Firmware: "BTMiner", Version: "20230925.13.REL", APIVersion: "1.4", Make: "MicroBT"}
		if err != nil || identity != want {
			t.Errorf("devdetails %s: identity = %+v, %v, want %+v", devdetails, identity, err, want)
		}
	}
}

func TestWhatsminerInvalidData(t *testing.T) {
	for _, devices := range []string{
		`[]`, `null`, `[{}]`, `[{"ASC":0}]`,
		`[{"ASC":0,"MHS av":1},{"ASC":0,"MHS av":1}]`,
		`[{"ASC":0,"Accepted":-1}]`,
		`[{"ASC":0,"MHS av":-1}]`,
		`[{"ASC":0,"MHS av":9e301},{"ASC":1,"MHS av":9e301}]`,
		`[{"ASC":0,"Accepted":18446744073709551615},{"ASC":1,"Accepted":1}]`,
	} {
		address, _ := fakeMiner(t, map[string]string{"devs": `{"STATUS":[{"STATUS":"S"}],"DEVS":` + devices + `}`})
		_, err := miner.NewWhatsminer(rpc.Client{Address: address}).Summary(context.Background())
		if !errors.Is(err, miner.ErrInvalidResponse) {
			t.Errorf("devices %s: error = %v, want ErrInvalidResponse", devices, err)
		}
	}
	for _, message := range []string{`{}`, `null`, `"invalid"`, `{"fw_ver":"1"}`, `{"api_ver":"whatsminer v"}`} {
		address, _ := fakeMiner(t, map[string]string{"get_version": `{"STATUS":"S","Msg":` + message + `}`})
		_, err := miner.NewWhatsminer(rpc.Client{Address: address}).Identify(context.Background())
		if !errors.Is(err, miner.ErrInvalidResponse) {
			t.Errorf("version %s: error = %v, want ErrInvalidResponse", message, err)
		}
	}
}

func TestNoFallbackOnOtherErrors(t *testing.T) {
	for _, payload := range []string{
		`{"STATUS":[{"STATUS":"E","Code":14,"Msg":"access denied","Description":"whatsminer v1.4"}]}`,
		`{"STATUS":[{"STATUS":"E","Code":14,"Msg":"invalid cmd","Description":"unknown firmware"}]}`,
		`{"STATUS":[{"STATUS":"E","Code":99,"Msg":"invalid cmd","Description":"whatsminer v1.4"}]}`,
	} {
		address, requests := fakeMiner(t, map[string]string{"summary": payload})
		_, err := miner.New(rpc.Client{Address: address}).Summary(context.Background())
		var apiErr *rpc.APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("API error was replaced: %v", err)
		}
		if len(requests) != 1 {
			t.Fatalf("error triggered extra requests: %d", len(requests))
		}
	}
}

func TestFallbackHonorsCancellationAndTimeout(t *testing.T) {
	for _, command := range []string{"version", "summary"} {
		fallback := "get_version"
		if command == "summary" {
			fallback = "devs"
		}
		address, _ := fakeMiner(t, map[string]string{command: fixture(t, "whatsminer-unsupported"), fallback: ""})
		backend := miner.New(rpc.Client{Address: address, Timeout: 50 * time.Millisecond})
		var err error
		if command == "version" {
			_, err = backend.Identify(context.Background())
		} else {
			_, err = backend.Summary(context.Background())
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s fallback error = %v, want deadline", command, err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if command == "version" {
			_, err = backend.Identify(ctx)
		} else {
			_, err = backend.Summary(ctx)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%s fallback error = %v, want cancellation", command, err)
		}
	}
}
