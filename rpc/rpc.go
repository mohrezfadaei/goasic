// Package rpc implements the JSON-over-TCP transport used by
// CGMiner/BMMiner/BTMiner-family firmware, porting pyasic's pyasic/rpc.
package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/mohrezfadaei/goasic/internal/contextutil"
)

const (
	// DefaultPort is the standard CGMiner API port.
	DefaultPort = 4028
	// DefaultTimeout bounds a complete request, including connection setup.
	DefaultTimeout = 5 * time.Second
	// DefaultMaxResponseBytes bounds memory used by a response.
	DefaultMaxResponseBytes = 4 << 20
)

// ErrResponseTooLarge indicates that a response exceeded the configured limit.
var ErrResponseTooLarge = errors.New("rpc: response too large")

// ErrInvalidResponse indicates that a received reply could not be decoded.
var ErrInvalidResponse = errors.New("rpc: invalid response")

// Request is a CGMiner JSON command. Parameter is omitted when empty.
type Request struct {
	Command   string `json:"command"`
	Parameter string `json:"parameter,omitempty"`
}

// Status describes the miner's result for a command.
type Status struct {
	Status      string `json:"STATUS"`
	When        int64  `json:"When"`
	Code        int    `json:"Code"`
	Message     string `json:"Msg"`
	Description string `json:"Description"`
}

// APIError represents an error or fatal status returned by the miner.
type APIError struct {
	Status Status
}

func (e *APIError) Error() string {
	return fmt.Sprintf("rpc: miner status %s (code %d): %s", e.Status.Status, e.Status.Code, e.Status.Message)
}

// Response preserves vendor-specific sections without changing JSON numbers.
type Response map[string]json.RawMessage

// Decode unmarshals a named response section into target.
func (r Response) Decode(section string, target any) error {
	raw, ok := r[section]
	if !ok {
		return fmt.Errorf("rpc: missing section %q", section)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("rpc: decode section %q: %w", section, err)
	}
	return nil
}

// Statuses decodes CGMiner status arrays or Whatsminer scalar status envelopes.
// Structured Msg payloads remain in the response for section decoding.
func (r Response) Statuses() ([]Status, error) {
	raw, ok := r["STATUS"]
	if !ok {
		return nil, nil
	}
	if raw = bytes.TrimSpace(raw); len(raw) > 0 && raw[0] == '"' {
		var status Status
		for key, target := range map[string]any{
			"STATUS": &status.Status, "When": &status.When,
			"Code": &status.Code, "Description": &status.Description,
		} {
			if _, exists := r[key]; exists {
				if err := r.Decode(key, target); err != nil {
					return nil, err
				}
			}
		}
		switch status.Status {
		case "S", "I", "W", "E", "F":
		default:
			return nil, fmt.Errorf("rpc: invalid scalar status %q", status.Status)
		}
		if message, exists := r["Msg"]; exists {
			if err := json.Unmarshal(message, &status.Message); err != nil {
				// Whatsminer uses Msg objects as successful response payloads.
				status.Message = string(message)
			}
		}
		return []Status{status}, nil
	}
	var statuses []Status
	if err := r.Decode("STATUS", &statuses); err != nil {
		return nil, err
	}
	return statuses, nil
}

// Client sends one command per TCP connection. Configure its fields before use;
// a configured client may be used concurrently.
type Client struct {
	// Address is a host:port endpoint; IPv6 addresses must use brackets.
	Address string
	// Timeout defaults to DefaultTimeout when zero. Negative values are invalid.
	Timeout time.Duration
	// MaxResponseBytes defaults to DefaultMaxResponseBytes when zero.
	MaxResponseBytes int
}

// NewClient returns a client for an explicit host:port endpoint.
func NewClient(address string) *Client {
	return &Client{Address: address}
}

// Do sends a JSON request and reads a NUL-terminated or EOF-terminated response.
// Miner error statuses return both the response and an *APIError. No commands
// are retried, since retrying a control command could repeat its side effects.
func (c *Client) Do(ctx context.Context, request Request) (Response, error) {
	if strings.TrimSpace(request.Command) == "" {
		return nil, errors.New("rpc: command must not be empty")
	}
	if c.Timeout < 0 || c.MaxResponseBytes < 0 {
		return nil, errors.New("rpc: timeout and response limit must not be negative")
	}
	timeout := c.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	limit := c.MaxResponseBytes
	if limit == 0 {
		limit = DefaultMaxResponseBytes
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("rpc: encode request: %w", err)
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", c.Address)
	if err != nil {
		return nil, requestError(ctx, "connect", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return nil, requestError(ctx, "set deadline", err)
		}
	}
	if _, err := io.Copy(conn, bytes.NewReader(payload)); err != nil {
		return nil, requestError(ctx, "write", err)
	}
	raw, err := readResponse(conn, limit)
	if err != nil {
		return nil, requestError(ctx, "read", err)
	}
	var response Response
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, fmt.Errorf("%w: decode response: %w", ErrInvalidResponse, err)
	}
	if response == nil {
		return nil, fmt.Errorf("%w: expected a JSON response object", ErrInvalidResponse)
	}
	statuses, err := response.Statuses()
	if err != nil {
		return response, fmt.Errorf("%w: %w", ErrInvalidResponse, err)
	}
	for _, status := range statuses {
		if status.Status == "E" || status.Status == "F" {
			return response, &APIError{Status: status}
		}
	}
	return response, nil
}

func requestError(ctx context.Context, operation string, err error) error {
	if ctxErr := contextutil.Err(ctx); ctxErr != nil {
		err = ctxErr
	}
	return fmt.Errorf("rpc: %s: %w", operation, err)
}

func readResponse(reader io.Reader, limit int) ([]byte, error) {
	var response []byte
	var chunk [4096]byte
	for {
		n, err := reader.Read(chunk[:])
		data := chunk[:n]
		end := bytes.IndexByte(data, 0)
		if end >= 0 {
			data = data[:end]
		}
		if len(data) > limit-len(response) {
			return nil, ErrResponseTooLarge
		}
		response = append(response, data...)
		if end >= 0 || errors.Is(err, io.EOF) {
			return response, nil
		}
		if err != nil {
			return nil, err
		}
	}
}
