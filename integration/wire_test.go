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

func exchangeWireFrame(t *testing.T, socketPath string, codec pyproc.Codec, encodedRequest []byte) wireResponse {
	t.Helper()
	conn, err := net.DialTimeout("unix", socketPath, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// Check the four-byte network-order prefix without using pyproc's framer.
	if err := binary.Write(conn, binary.BigEndian, uint32(len(encodedRequest))); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(encodedRequest); err != nil {
		t.Fatal(err)
	}
	var responseSize uint32
	if err := binary.Read(conn, binary.BigEndian, &responseSize); err != nil {
		t.Fatal(err)
	}
	if responseSize == 0 || responseSize > 10*1024*1024 {
		t.Fatalf("invalid response frame size %d", responseSize)
	}
	encodedResponse := make([]byte, responseSize)
	if _, err := io.ReadFull(conn, encodedResponse); err != nil {
		t.Fatal(err)
	}
	var response wireResponse
	if err := codec.Unmarshal(encodedResponse, &response); err != nil {
		t.Fatal(err)
	}
	if response.ID == nil || response.OK == nil {
		t.Fatal("response must contain id and ok")
	}
	return response
}

// TestWire checks the public codecs directly because Pool always speaks JSON.
func TestWire(t *testing.T) {
	for _, codecCase := range []struct {
		codec     pyproc.CodecType
		malformed []byte
	}{
		{pyproc.CodecJSON, []byte(`{"id":`)},
		{pyproc.CodecMessagePack, []byte{0xc1}}, // Reserved MessagePack byte.
	} {
		t.Run(string(codecCase.codec), func(t *testing.T) {
			codec, err := pyproc.NewCodec(codecCase.codec)
			if err != nil {
				t.Fatal(err)
			}
			worker := pyproc.NewWorker(contractWorkerConfig(t, string(codecCase.codec)), nil)
			if err := worker.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := worker.Stop(); err != nil {
					t.Error(err)
				}
			})
			socketPath := worker.GetSocketPath()
			errorReply := exchangeWireFrame(t, socketPath, codec, codecCase.malformed)
			if *errorReply.ID != 0 || *errorReply.OK || errorReply.Error == "" {
				t.Fatalf("expected malformed request error, got id=%d ok=%t error=%q", *errorReply.ID, *errorReply.OK, errorReply.Error)
			}

			// A fresh connection must work after the malformed request.
			// Check exact ID preservation above the range of float64 integers.
			const requestID uint64 = 1<<53 + 1
			encodedRequest, err := codec.Marshal(map[string]any{
				"id": requestID, "method": "square", "body": 12, "future_field": true,
			})
			if err != nil {
				t.Fatal(err)
			}
			squareReply := exchangeWireFrame(t, socketPath, codec, encodedRequest)
			if *squareReply.ID != requestID || !*squareReply.OK || squareReply.Body != 144 || squareReply.Error != "" {
				t.Fatalf("unexpected response id=%d ok=%t body=%d error=%q", *squareReply.ID, *squareReply.OK, squareReply.Body, squareReply.Error)
			}
		})
	}
}
