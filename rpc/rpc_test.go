package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

// serve runs one request against a local TCP server, with no miner required.
func serve(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		handle(conn)
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return listener.Addr().String()
}

func TestDoRequestAndResponse(t *testing.T) {
	for _, parameter := range []string{"", "0", `pool,"worker\\name`} {
		t.Run(parameter, func(t *testing.T) {
			request := Request{Command: "summary", Parameter: parameter}
			address := serve(t, func(conn net.Conn) {
				var wire map[string]string
				if err := json.NewDecoder(conn).Decode(&wire); err != nil {
					t.Error(err)
					return
				}
				want := map[string]string{"command": "summary"}
				if parameter != "" {
					want["parameter"] = parameter
				}
				if !reflect.DeepEqual(wire, want) {
					t.Errorf("request = %v, want %v", wire, want)
				}
				// Split the JSON across writes and keep the socket open after NUL.
				_, _ = io.WriteString(conn, `{"STATUS":[{"STATUS":"S","Code":11}],`)
				_, _ = io.WriteString(conn, `"SUMMARY":[{"Accepted":9007199254740993}],"id":1}`+"\x00")
				var probe [1]byte
				_, _ = conn.Read(probe[:])
			})
			response, err := NewClient(address).Do(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			var summary []struct{ Accepted int64 }
			if err := response.Decode("SUMMARY", &summary); err != nil {
				t.Fatal(err)
			}
			if len(summary) != 1 || summary[0].Accepted != 9007199254740993 {
				t.Fatalf("summary = %+v", summary)
			}
		})
	}
}

func TestDoResponses(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		wantErr bool
		apiErr  bool
	}{
		{"EOF", `{"VERSION":[{"API":"3.1"}]}`, false, false},
		{"warning", `{"STATUS":[{"STATUS":"W","Msg":"warning"}]}`, false, false},
		{"scalar success payload", `{"STATUS":"S","Code":131,"Msg":{"fw_ver":"20230925.13.REL"}}`, false, false},
		{"scalar error", `{"STATUS":"E","Code":14,"Msg":"invalid cmd"}`, true, true},
		{"scalar fatal object", `{"STATUS":"F","Code":1,"Msg":{"reason":"failed"}}`, true, true},
		{"malformed scalar code", `{"STATUS":"S","Code":"invalid","Msg":{}}`, true, false},
		{"error", `{"STATUS":[{"STATUS":"E","Code":14,"Msg":"denied"}]}`, true, true},
		{"fatal after success", `{"STATUS":[{"STATUS":"S"},{"STATUS":"F","Code":1}]}`, true, true},
		{"invalid JSON", `{"STATUS":`, true, false},
		{"invalid status", `{"STATUS":"broken"}`, true, false},
		{"empty", "", true, false},
		{"null", "null", true, false},
		{"array", "[]", true, false},
		{"trailing JSON", `{} {}`, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			address := serve(t, func(conn net.Conn) {
				var request Request
				if err := json.NewDecoder(conn).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				_, _ = io.WriteString(conn, tc.payload)
			})
			response, err := NewClient(address).Do(context.Background(), Request{Command: "version"})
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr = %v", err, tc.wantErr)
			}
			var apiErr *APIError
			if errors.As(err, &apiErr) != tc.apiErr {
				t.Fatalf("error = %v, want APIError = %v", err, tc.apiErr)
			}
			if tc.apiErr && response == nil {
				t.Fatal("miner error discarded the response")
			}
		})
	}
}

func TestDoResponseLimit(t *testing.T) {
	address := serve(t, func(conn net.Conn) {
		var request Request
		_ = json.NewDecoder(conn).Decode(&request)
		_, _ = io.WriteString(conn, `{"large":"`+strings.Repeat("x", 4096)+`"}`)
	})
	client := NewClient(address)
	client.MaxResponseBytes = 32
	_, err := client.Do(context.Background(), Request{Command: "stats"})
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("error = %v, want ErrResponseTooLarge", err)
	}
}

func TestDoCancellation(t *testing.T) {
	for _, mode := range []string{"cancel", "client timeout", "context deadline"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			want := context.Canceled
			if mode == "context deadline" {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, 100*time.Millisecond)
				defer stop()
				want = context.DeadlineExceeded
			}
			address := serve(t, func(conn net.Conn) {
				var request Request
				if err := json.NewDecoder(conn).Decode(&request); err != nil {
					return
				}
				if mode == "cancel" {
					cancel()
				}
				// Wait for cancellation to close the client's socket.
				_, _ = io.Copy(io.Discard, conn)
			})
			client := NewClient(address)
			if mode == "client timeout" {
				client.Timeout = 100 * time.Millisecond
				want = context.DeadlineExceeded
			}
			_, err := client.Do(ctx, Request{Command: "summary"})
			if !errors.Is(err, want) {
				t.Fatalf("error = %v, want %v", err, want)
			}
		})
	}
}

func TestDoInvalidRequests(t *testing.T) {
	for _, tc := range []struct {
		client  Client
		command string
	}{
		{Client{}, ""},
		{Client{}, "  "},
		{Client{Timeout: -1}, "summary"},
		{Client{MaxResponseBytes: -1}, "summary"},
		{Client{Address: "invalid-address"}, "summary"},
	} {
		if _, err := tc.client.Do(context.Background(), Request{Command: tc.command}); err == nil {
			t.Errorf("client %+v accepted command %q", tc.client, tc.command)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewClient("127.0.0.1:4028").Do(ctx, Request{Command: "summary"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestReadResponse(t *testing.T) {
	for _, input := range []string{"{}", "{}\x00ignored"} {
		got, err := readResponse(strings.NewReader(input), 2)
		if err != nil || string(got) != "{}" {
			t.Fatalf("readResponse(%q) = %q, %v", input, got, err)
		}
	}
	// Force byte-by-byte reads to exercise a fragmented frame.
	got, err := readResponse(byteReader{strings.NewReader("{}\x00")}, 2)
	if err != nil || !bytes.Equal(got, []byte("{}")) {
		t.Fatalf("fragmented response = %q, %v", got, err)
	}
}

type byteReader struct{ io.Reader }

func (r byteReader) Read(p []byte) (int, error) { return r.Reader.Read(p[:1]) }

func TestResponseDecode(t *testing.T) {
	response := Response{"VALUE": json.RawMessage(`"text"`)}
	var number int
	if err := response.Decode("MISSING", &number); err == nil {
		t.Fatal("missing section did not return an error")
	}
	if err := response.Decode("VALUE", &number); err == nil {
		t.Fatal("invalid target type did not return an error")
	}
}
