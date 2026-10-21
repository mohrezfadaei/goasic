package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"

	"github.com/mohrezfadaei/goasic/factory"
	"github.com/mohrezfadaei/goasic/miner"
	"github.com/mohrezfadaei/goasic/rpc"
)

const usage = `Usage: goasic COMMAND [flags] [targets]

Commands:
  identify   Read firmware identity from a host:port endpoint
  summary    Read normalized summary metrics from a host:port endpoint
  pools      Read configured pools from a host:port endpoint
  watch      Stream summary samples from a host:port endpoint as JSON Lines
  scan       Discover miners at host:port endpoints or in a CIDR subnet

All commands write JSON to stdout and diagnostics to stderr.
Flags must precede targets. Use goasic COMMAND -help for command flags.
`

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stderr, usage)
		return 2
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		if len(args) != 1 {
			return usageError(stderr, "use goasic COMMAND -help for command flags")
		}
		if _, err := io.WriteString(stdout, usage); err != nil {
			return reportError(stderr, err)
		}
		return 0
	case "identify", "summary", "pools":
		return runQuery(ctx, args[0], args[1:], stdout, stderr)
	case "scan":
		return runScan(ctx, args[1:], stdout, stderr)
	case "watch":
		return runWatch(ctx, args[1:], stdout, stderr)
	default:
		return usageError(stderr, "unknown command %q; use goasic -help", args[0])
	}
}

func commandFlags(command, targets string, stderr io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprintf(stderr, "Usage: goasic %s [flags] %s\n", command, targets)
		flags.PrintDefaults()
	}
	return flags
}

func parseFlags(flags *flag.FlagSet, args []string) (int, bool) {
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, false
		}
		return 2, false
	}
	return 0, true
}

func runQuery(ctx context.Context, command string, args []string, stdout, stderr io.Writer) int {
	flags := commandFlags(command, "HOST:PORT", stderr)
	timeout := flags.Duration("timeout", rpc.DefaultTimeout, "per-request timeout (must be positive)")
	if code, ok := parseFlags(flags, args); !ok {
		return code
	}
	if flags.NArg() != 1 {
		return usageError(stderr, "%s requires exactly one HOST:PORT; flags must precede the target", command)
	}
	if *timeout <= 0 {
		return usageError(stderr, "timeout must be positive")
	}
	address := flags.Arg(0)
	if !validEndpoint(address) {
		return usageError(stderr, "invalid HOST:PORT endpoint %q", address)
	}
	backend := miner.NewCGMiner(rpc.Client{Address: address, Timeout: *timeout})
	var result any
	var err error
	switch command {
	case "identify":
		result, err = backend.Identify(ctx)
	case "summary":
		result, err = backend.Summary(ctx)
	case "pools":
		result, err = backend.Pools(ctx)
	}
	if err != nil {
		return reportError(stderr, err)
	}
	if err := writeJSON(stdout, result); err != nil {
		return reportError(stderr, err)
	}
	return 0
}

type scanEntry struct {
	Address  string `json:"address"`
	Detected bool   `json:"detected"`
	Error    string `json:"error,omitempty"`
}

type scanReport struct {
	Complete bool        `json:"complete"`
	Results  []scanEntry `json:"results"`
}

func runScan(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := commandFlags("scan", "HOST:PORT... | -cidr CIDR", stderr)
	cidr := flags.String("cidr", "", "subnet to scan instead of explicit endpoints")
	port := flags.Uint("port", rpc.DefaultPort, "subnet API port (1-65535; requires -cidr)")
	timeout := flags.Duration("timeout", rpc.DefaultTimeout, "per-probe timeout (must be positive)")
	deadline := flags.Duration("deadline", 0, "overall scan deadline (0 disables the deadline)")
	concurrency := flags.Int("concurrency", factory.DefaultConcurrency, "maximum simultaneous probes")
	maxHosts := flags.Int("max-hosts", factory.DefaultMaxHosts, "maximum number of unique targets")
	if code, ok := parseFlags(flags, args); !ok {
		return code
	}
	if *timeout <= 0 || *deadline < 0 || *concurrency <= 0 || *maxHosts <= 0 || *port == 0 || *port > 65535 {
		return usageError(stderr, "timeout, concurrency, max-hosts, and port must be positive; deadline must not be negative; port must be at most 65535")
	}
	var cidrSet, portSet bool
	flags.Visit(func(f *flag.Flag) {
		cidrSet = cidrSet || f.Name == "cidr"
		portSet = portSet || f.Name == "port"
	})
	if (cidrSet && (*cidr == "" || flags.NArg() != 0)) || (!cidrSet && flags.NArg() == 0) {
		return usageError(stderr, "scan requires either -cidr CIDR or explicit HOST:PORT endpoints")
	}
	if portSet && !cidrSet {
		return usageError(stderr, "-port requires -cidr; explicit endpoints include their ports")
	}
	if *deadline > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *deadline)
		defer cancel()
	}
	scanner := factory.Scanner{
		Concurrency: *concurrency, Timeout: *timeout, MaxHosts: *maxHosts, Port: uint16(*port),
	}
	var results []factory.ScanResult
	var err error
	if cidrSet {
		results, err = scanner.ScanSubnet(ctx, *cidr)
	} else {
		results, err = scanner.Scan(ctx, flags.Args())
	}
	// Validation errors have no results. Context errors still produce a report
	// so a cancelled scan remains usable by scripts, even before the first probe.
	if err != nil && results == nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return usageError(stderr, "%v", err)
	}
	report := scanReport{Complete: err == nil, Results: make([]scanEntry, 0, len(results))}
	for _, result := range results {
		entry := scanEntry{Address: result.Address, Detected: result.Miner != nil && result.Err == nil}
		if result.Err != nil {
			entry.Error = result.Err.Error()
		}
		report.Results = append(report.Results, entry)
	}
	if writeErr := writeJSON(stdout, report); writeErr != nil {
		return reportError(stderr, writeErr)
	}
	if err != nil {
		return reportError(stderr, err)
	}
	return 0
}

func validEndpoint(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil || strings.TrimSpace(host) == "" {
		return false
	}
	number, err := strconv.ParseUint(port, 10, 16)
	return err == nil && number != 0
}

func writeJSON(output io.Writer, value any) error {
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("write JSON output: %w", err)
	}
	return nil
}

func usageError(stderr io.Writer, format string, args ...any) int {
	_, _ = fmt.Fprintf(stderr, "goasic: "+format+"\n", args...)
	return 2
}

func reportError(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "goasic: %v\n", err)
	if errors.Is(err, context.Canceled) {
		return 130
	}
	return 1
}
