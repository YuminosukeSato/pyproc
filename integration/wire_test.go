package integration_test

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/YuminosukeSato/pyproc/pkg/pyproc"
)

// Read protocol fields independently of the implementation in internal/protocol.
// Pointers distinguish zero values from missing fields in error responses.
type wireResponse struct {
	ID    *uint64 `json:"id" msgpack:"id"`
	OK    *bool   `json:"ok" msgpack:"ok"`
	Body  int     `json:"body" msgpack:"body"`
	Error string  `json:"error" msgpack:"error"`
}

func exchange(t *testing.T, path string, codec pyproc.Codec, payload []byte) wireResponse {
	t.Helper()
	conn, err := net.DialTimeout("unix", path, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// Check the four-byte network-order prefix without using pyproc's framer.
	if err := binary.Write(conn, binary.BigEndian, uint32(len(payload))); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	var length uint32
	if err := binary.Read(conn, binary.BigEndian, &length); err != nil {
		t.Fatal(err)
	}
	if length == 0 || length > 10*1024*1024 {
		t.Fatalf("invalid response frame size %d", length)
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(conn, body); err != nil {
		t.Fatal(err)
	}
	var response wireResponse
	if err := codec.Unmarshal(body, &response); err != nil {
		t.Fatal(err)
	}
	if response.ID == nil || response.OK == nil {
		t.Fatal("response must contain id and ok")
	}
	return response
}

// TestWire checks the public codecs directly because Pool always speaks JSON.
func TestWire(t *testing.T) {
	for _, tc := range []struct {
		codec     pyproc.CodecType
		malformed []byte
	}{
		{pyproc.CodecJSON, []byte(`{"id":`)},
		{pyproc.CodecMessagePack, []byte{0xc1}}, // Reserved MessagePack byte.
	} {
		t.Run(string(tc.codec), func(t *testing.T) {
			codec, err := pyproc.NewCodec(tc.codec)
			if err != nil {
				t.Fatal(err)
			}
			worker := pyproc.NewWorker(workerConfig(t, string(tc.codec)), nil)
			if err := worker.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := worker.Stop(); err != nil {
					t.Error(err)
				}
			})
			path := worker.GetSocketPath()
			bad := exchange(t, path, codec, tc.malformed)
			if *bad.ID != 0 || *bad.OK || bad.Error == "" {
				t.Fatalf("expected malformed request error, got id=%d ok=%t error=%q", *bad.ID, *bad.OK, bad.Error)
			}

			// A fresh connection must work after the malformed request.
			// Check exact ID preservation above the range of float64 integers.
			const id uint64 = 1<<53 + 1
			payload, err := codec.Marshal(map[string]any{
				"id": id, "method": "square", "body": 12, "future_field": true,
			})
			if err != nil {
				t.Fatal(err)
			}
			resp := exchange(t, path, codec, payload)
			if *resp.ID != id || !*resp.OK || resp.Body != 144 || resp.Error != "" {
				t.Fatalf("unexpected response id=%d ok=%t body=%d error=%q", *resp.ID, *resp.OK, resp.Body, resp.Error)
			}
		})
	}
}
