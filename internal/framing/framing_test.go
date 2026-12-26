package framing

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"

	"github.com/YuminosukeSato/pyproc/internal/protocol"
)

func TestFramer_WriteMessage(t *testing.T) {
	requestCases := []struct {
		name    string
		request *protocol.Request
		wantErr bool
	}{
		{
			name: "simple request",
			request: &protocol.Request{
				ID:     1,
				Method: "echo",
				Body:   []byte(`{"message":"hello"}`),
			},
			wantErr: false,
		},
		{
			name: "empty body request",
			request: &protocol.Request{
				ID:     2,
				Method: "ping",
				Body:   []byte(`{}`),
			},
			wantErr: false,
		},
		{
			name: "large body request",
			request: &protocol.Request{
				ID:     3,
				Method: "process",
				Body:   []byte(`{"data":"` + "x" + `"}`),
			},
			wantErr: false,
		},
	}

	for _, testCase := range requestCases {
		t.Run(testCase.name, func(t *testing.T) {
			var stream bytes.Buffer
			framer := NewFramer(&stream)

			// Marshal the request
			encodedRequest, err := testCase.request.Marshal()
			if err != nil {
				t.Fatalf("failed to marshal request: %v", err)
			}

			// Write the message
			err = framer.WriteMessage(encodedRequest)
			if (err != nil) != testCase.wantErr {
				t.Errorf("WriteMessage() error = %v, wantErr %v", err, testCase.wantErr)
				return
			}

			if !testCase.wantErr {
				// Verify the frame structure
				encodedFrame := stream.Bytes()
				if len(encodedFrame) < 4 {
					t.Fatal("frame too short")
				}

				// Check length header
				lengthPrefix := encodedFrame[:4]
				declaredPayloadBytes := binary.BigEndian.Uint32(lengthPrefix)
				if int(declaredPayloadBytes) != len(encodedRequest) {
					t.Errorf("length mismatch: header=%d, actual=%d", declaredPayloadBytes, len(encodedRequest))
				}

				// Check payload
				payload := encodedFrame[4:]
				if !bytes.Equal(payload, encodedRequest) {
					t.Error("payload mismatch")
				}
			}
		})
	}
}

func TestFramer_ReadMessage(t *testing.T) {
	responseCases := []struct {
		name     string
		response *protocol.Response
		wantErr  bool
	}{
		{
			name: "simple response",
			response: &protocol.Response{
				ID:   1,
				OK:   true,
				Body: []byte(`{"result":"success"}`),
			},
			wantErr: false,
		},
		{
			name: "error response",
			response: &protocol.Response{
				ID:       2,
				OK:       false,
				ErrorMsg: "something went wrong",
			},
			wantErr: false,
		},
	}

	for _, testCase := range responseCases {
		t.Run(testCase.name, func(t *testing.T) {
			// Marshal the response
			encodedResponse, err := testCase.response.Marshal()
			if err != nil {
				t.Fatalf("failed to marshal response: %v", err)
			}

			// Create a frame with the response
			var stream bytes.Buffer
			writer := NewFramer(&stream)
			if err := writer.WriteMessage(encodedResponse); err != nil {
				t.Fatalf("failed to write message: %v", err)
			}

			// Read the message back
			reader := NewFramer(&stream)
			receivedPayload, err := reader.ReadMessage()
			if (err != nil) != testCase.wantErr {
				t.Errorf("ReadMessage() error = %v, wantErr %v", err, testCase.wantErr)
				return
			}

			if !testCase.wantErr {
				// Verify the read message matches original
				if !bytes.Equal(receivedPayload, encodedResponse) {
					t.Error("read message doesn't match original")
				}

				// Verify we can unmarshal it back
				var decodedResponse protocol.Response
				if err := decodedResponse.Unmarshal(receivedPayload); err != nil {
					t.Errorf("failed to unmarshal response: %v", err)
				}
				if decodedResponse.ID != testCase.response.ID {
					t.Errorf("ID mismatch: got=%d, want=%d", decodedResponse.ID, testCase.response.ID)
				}
			}
		})
	}
}

func TestFramer_MaxFrameSize(t *testing.T) {
	var stream bytes.Buffer
	maxPayloadBytes := 100
	framer := NewFramerWithMaxSize(&stream, maxPayloadBytes)

	// Try to write a message larger than max size
	oversizedPayload := make([]byte, maxPayloadBytes+1)
	err := framer.WriteMessage(oversizedPayload)
	if err == nil {
		t.Error("expected error for oversized message")
	}
}

func TestFramer_PartialRead(t *testing.T) {
	// Create a valid frame
	request := &protocol.Request{
		ID:     1,
		Method: "test",
		Body:   []byte(`{"test":true}`),
	}
	encodedRequest, _ := request.Marshal()

	var stream bytes.Buffer
	writer := NewFramer(&stream)
	_ = writer.WriteMessage(encodedRequest)

	// Simulate partial read by creating a reader that returns data in chunks
	encodedFrame := stream.Bytes()
	chunkedStream := &chunkedReader{
		encodedFrame: encodedFrame,
		chunkSize:    10, // Read 10 bytes at a time
	}

	reader := NewFramer(chunkedStream)
	receivedPayload, err := reader.ReadMessage()
	if err != nil {
		t.Fatalf("failed to read message: %v", err)
	}

	if !bytes.Equal(receivedPayload, encodedRequest) {
		t.Error("partial read resulted in corrupted message")
	}
}

// chunkedReader simulates reading data in small chunks
type chunkedReader struct {
	encodedFrame []byte
	offset       int
	chunkSize    int
}

func (r *chunkedReader) Read(destination []byte) (n int, err error) {
	if r.offset >= len(r.encodedFrame) {
		return 0, io.EOF
	}

	remainingBytes := len(r.encodedFrame) - r.offset
	readSize := r.chunkSize
	if readSize > remainingBytes {
		readSize = remainingBytes
	}
	if readSize > len(destination) {
		readSize = len(destination)
	}

	copy(destination, r.encodedFrame[r.offset:r.offset+readSize])
	r.offset += readSize
	return readSize, nil
}

func (r *chunkedReader) Write(_ []byte) (n int, err error) {
	return 0, io.ErrClosedPipe
}

func TestFramer_ReadMessage_EOF(t *testing.T) {
	stream := &bytes.Buffer{}
	framer := NewFramer(stream)
	_, err := framer.ReadMessage()
	if err != io.EOF {
		t.Errorf("expected io.EOF, got %v", err)
	}
}

func TestFramer_ReadMessage_FrameTooLarge(t *testing.T) {
	var stream bytes.Buffer
	lengthPrefix := make([]byte, 4)
	binary.BigEndian.PutUint32(lengthPrefix, DefaultMaxFrameSize+1)
	stream.Write(lengthPrefix)

	framer := NewFramer(&stream)
	_, err := framer.ReadMessage()
	if err == nil {
		t.Error("expected error for oversized frame")
	}
}

func TestUnmarshalFrame_TooShort(t *testing.T) {
	encodedFrame := make([]byte, FrameHeaderSize-1)
	_, err := UnmarshalFrame(encodedFrame)
	if err == nil {
		t.Error("expected error for short frame")
	}
}

func TestUnmarshalFrame_InvalidMagic(t *testing.T) {
	encodedFrame := make([]byte, FrameHeaderSize)
	encodedFrame[0], encodedFrame[1] = 0x00, 0x00
	_, err := UnmarshalFrame(encodedFrame)
	if err == nil {
		t.Error("expected error for invalid magic")
	}
}

func TestUnmarshalFrame_LengthMismatch(t *testing.T) {
	frame := NewFrame(1, []byte("test"))
	encodedFrame := frame.Marshal()
	encodedFrame = append(encodedFrame, 0x00)
	_, err := UnmarshalFrame(encodedFrame)
	if err == nil {
		t.Error("expected error for length mismatch")
	}
}

func TestUnmarshalFrame_CRCMismatch(t *testing.T) {
	frame := NewFrame(1, []byte("test"))
	encodedFrame := frame.Marshal()
	encodedFrame[len(encodedFrame)-1] ^= 0xFF
	_, err := UnmarshalFrame(encodedFrame)
	if err == nil {
		t.Error("expected error for CRC mismatch")
	}
}

func TestWriteFrame_NonEnhancedMode(t *testing.T) {
	var stream bytes.Buffer
	framer := NewFramer(&stream)
	frame := NewFrame(1, []byte("test"))
	if err := framer.WriteFrame(frame); err != nil {
		t.Errorf("WriteFrame failed: %v", err)
	}
}

func TestWriteFrame_EnhancedMode(t *testing.T) {
	var stream bytes.Buffer
	framer := NewEnhancedFramer(&stream)
	frame := NewFrame(1, []byte("test"))
	if err := framer.WriteFrame(frame); err != nil {
		t.Errorf("WriteFrame failed: %v", err)
	}
}

func TestWriteFrame_EnhancedMode_TooLarge(t *testing.T) {
	var stream bytes.Buffer
	framer := NewFramerWithMaxSize(&stream, 10)
	framer.useEnhancedHeader = true
	frame := NewFrame(1, make([]byte, 100))
	if err := framer.WriteFrame(frame); err == nil {
		t.Error("expected error for oversized payload")
	}
}

func TestReadFrame_NonEnhancedMode(t *testing.T) {
	var stream bytes.Buffer
	writer := NewFramer(&stream)
	_ = writer.WriteMessage([]byte("test"))

	reader := NewFramer(&stream)
	frame, err := reader.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame failed: %v", err)
	}
	if string(frame.Payload) != "test" {
		t.Errorf("unexpected payload: %s", frame.Payload)
	}
}

func TestReadFrame_EnhancedMode(t *testing.T) {
	var stream bytes.Buffer
	writer := NewEnhancedFramer(&stream)
	frame := NewFrame(42, []byte("hello"))
	_ = writer.WriteFrame(frame)

	reader := NewEnhancedFramer(&stream)
	receivedFrame, err := reader.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame failed: %v", err)
	}
	if receivedFrame.Header.RequestID != 42 {
		t.Errorf("unexpected request ID: %d", receivedFrame.Header.RequestID)
	}
}

func TestReadFrame_EnhancedMode_EOF(t *testing.T) {
	stream := &bytes.Buffer{}
	framer := NewEnhancedFramer(stream)
	_, err := framer.ReadFrame()
	if err != io.EOF {
		t.Errorf("expected io.EOF, got %v", err)
	}
}

func TestReadFrame_EnhancedMode_InvalidMagic(t *testing.T) {
	var stream bytes.Buffer
	stream.Write([]byte{0x00, 0x00})
	framer := NewEnhancedFramer(&stream)
	_, err := framer.ReadFrame()
	if err == nil {
		t.Error("expected error for invalid magic")
	}
}

type failingStream struct{}

func (e *failingStream) Write(_ []byte) (int, error) { return 0, io.ErrShortWrite }
func (e *failingStream) Read(_ []byte) (int, error)  { return 0, io.ErrUnexpectedEOF }

func TestWriteMessage_WriteError(t *testing.T) {
	framer := NewFramer(&failingStream{})
	err := framer.WriteMessage([]byte("test"))
	if err == nil {
		t.Error("expected write error")
	}
}

func TestWriteFrame_WriteError(t *testing.T) {
	framer := NewEnhancedFramer(&failingStream{})
	frame := NewFrame(1, []byte("test"))
	err := framer.WriteFrame(frame)
	if err == nil {
		t.Error("expected write error")
	}
}

func TestReadMessage_ReadDataError(t *testing.T) {
	var stream bytes.Buffer
	lengthPrefix := make([]byte, 4)
	binary.BigEndian.PutUint32(lengthPrefix, 10)
	stream.Write(lengthPrefix)
	stream.Write([]byte("short"))

	framer := NewFramer(&stream)
	_, err := framer.ReadMessage()
	if err == nil {
		t.Error("expected read data error")
	}
}

func TestReadFrame_EnhancedMode_HeaderReadError(t *testing.T) {
	var stream bytes.Buffer
	stream.Write([]byte{MagicByte1, MagicByte2})

	framer := NewEnhancedFramer(&stream)
	_, err := framer.ReadFrame()
	if err == nil {
		t.Error("expected header read error")
	}
}

func TestReadFrame_EnhancedMode_FrameTooLarge(t *testing.T) {
	var stream bytes.Buffer
	stream.Write([]byte{MagicByte1, MagicByte2})
	lengthPrefix := make([]byte, 4)
	binary.BigEndian.PutUint32(lengthPrefix, DefaultMaxFrameSize+FrameHeaderSize+1)
	stream.Write(lengthPrefix)
	stream.Write(make([]byte, 12))

	framer := NewEnhancedFramer(&stream)
	_, err := framer.ReadFrame()
	if err == nil {
		t.Error("expected frame too large error")
	}
}

type prefixOnlyWriter struct {
	prefixBytesWritten int
}

func (w *prefixOnlyWriter) Write(chunk []byte) (int, error) {
	if w.prefixBytesWritten == 0 {
		w.prefixBytesWritten = len(chunk)
		return len(chunk), nil
	}
	return 0, io.ErrShortWrite
}
func (w *prefixOnlyWriter) Read(_ []byte) (int, error) { return 0, io.EOF }

func TestWriteMessage_DataWriteError(t *testing.T) {
	framer := NewFramer(&prefixOnlyWriter{})
	err := framer.WriteMessage([]byte("test"))
	if err == nil {
		t.Error("expected data write error")
	}
}

type failingReader struct{}

func (r *failingReader) Read(_ []byte) (int, error)  { return 0, io.ErrUnexpectedEOF }
func (r *failingReader) Write(_ []byte) (int, error) { return 0, nil }

func TestReadMessage_LengthReadError(t *testing.T) {
	framer := NewFramer(&failingReader{})
	_, err := framer.ReadMessage()
	if err == nil || err == io.EOF {
		t.Errorf("expected non-EOF read error, got %v", err)
	}
}

func TestReadFrame_EnhancedMode_PayloadReadError(t *testing.T) {
	var stream bytes.Buffer
	stream.Write([]byte{MagicByte1, MagicByte2})
	lengthPrefix := make([]byte, 4)
	binary.BigEndian.PutUint32(lengthPrefix, FrameHeaderSize+10)
	stream.Write(lengthPrefix)
	stream.Write(make([]byte, 8))

	framer := NewEnhancedFramer(&stream)
	_, err := framer.ReadFrame()
	if err == nil {
		t.Error("expected payload read error")
	}
}

func TestReadFrame_EnhancedMode_EmptyPayload(t *testing.T) {
	var stream bytes.Buffer
	frame := NewFrame(1, []byte{})
	writer := NewEnhancedFramer(&stream)
	_ = writer.WriteFrame(frame)

	reader := NewEnhancedFramer(&stream)
	receivedFrame, err := reader.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame failed: %v", err)
	}
	if len(receivedFrame.Payload) != 0 {
		t.Errorf("expected empty payload, got %d bytes", len(receivedFrame.Payload))
	}
}

func TestReadFrame_NonEnhancedMode_Error(t *testing.T) {
	framer := NewFramer(&failingStream{})
	_, err := framer.ReadFrame()
	if err == nil {
		t.Error("expected read error")
	}
}

func TestReadFrame_EnhancedMode_MagicReadError(t *testing.T) {
	framer := NewEnhancedFramer(&failingReader{})
	_, err := framer.ReadFrame()
	if err == nil || err == io.EOF {
		t.Errorf("expected non-EOF magic read error, got %v", err)
	}
}

type truncatedPayloadReader struct {
	readStep int
}

func (r *truncatedPayloadReader) Read(destination []byte) (int, error) {
	switch r.readStep {
	case 0:
		destination[0], destination[1] = MagicByte1, MagicByte2
		r.readStep++
		return 2, nil
	case 1:
		remainingHeader := make([]byte, FrameHeaderSize-2)
		binary.BigEndian.PutUint32(remainingHeader[0:4], FrameHeaderSize+10)
		copy(destination, remainingHeader)
		r.readStep++
		return FrameHeaderSize - 2, nil
	default:
		return 0, io.ErrUnexpectedEOF
	}
}
func (r *truncatedPayloadReader) Write(_ []byte) (int, error) { return 0, nil }

func TestReadFrame_EnhancedMode_PayloadReadErrorActual(t *testing.T) {
	framer := NewEnhancedFramer(&truncatedPayloadReader{})
	_, err := framer.ReadFrame()
	if err == nil {
		t.Error("expected payload read error")
	}
}
