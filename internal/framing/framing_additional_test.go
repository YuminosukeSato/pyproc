package framing

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func TestWriteMessageTooLarge(t *testing.T) {
	stream := &bytes.Buffer{}
	framer := NewFramerWithMaxSize(stream, 2)
	if err := framer.WriteMessage([]byte{1, 2, 3}); err == nil {
		t.Fatalf("expected error for oversized message")
	}
}

func TestReadMessageTooLarge(t *testing.T) {
	stream := &bytes.Buffer{}
	lengthPrefix := make([]byte, 4)
	binary.BigEndian.PutUint32(lengthPrefix, 5)
	stream.Write(lengthPrefix)
	stream.Write([]byte{1, 2, 3, 4, 5})

	framer := NewFramerWithMaxSize(stream, 2)
	_, err := framer.ReadMessage()
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected max frame size error, got %v", err)
	}
}

func TestReadFrameInvalidMagic(t *testing.T) {
	stream := bytes.NewBuffer([]byte{0x00, 0x00, 0x00, 0x05, 0x00, 0x00})
	framer := NewEnhancedFramer(stream)
	if _, err := framer.ReadFrame(); err == nil {
		t.Fatalf("expected invalid magic error")
	}
}

func TestEnhancedFrameRoundTrip(t *testing.T) {
	frame := NewFrame(7, []byte("hello"))
	stream := &bytes.Buffer{}
	writer := NewEnhancedFramer(stream)
	if err := writer.WriteFrame(frame); err != nil {
		t.Fatalf("WriteFrame failed: %v", err)
	}

	reader := NewEnhancedFramer(bytes.NewBuffer(stream.Bytes()))
	decodedFrame, err := reader.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame failed: %v", err)
	}
	if decodedFrame.Header.RequestID != 7 || string(decodedFrame.Payload) != "hello" {
		t.Fatalf("unexpected frame: %+v", decodedFrame)
	}
}

func TestEnhancedFrameTooLarge(t *testing.T) {
	frame := NewFrame(1, []byte{1, 2, 3, 4})
	stream := &bytes.Buffer{}
	framer := NewEnhancedFramer(stream)
	framer.maxPayloadBytes = 2
	if err := framer.WriteFrame(frame); err == nil {
		t.Fatalf("expected error for oversized frame")
	}
}

func TestEnhancedFrameLengthExceedsMax(t *testing.T) {
	stream := &bytes.Buffer{}
	framer := NewEnhancedFramer(stream)
	framer.maxPayloadBytes = 2
	frame := NewFrame(1, []byte{1, 2, 3, 4})
	stream.Write(frame.Marshal())
	reader := NewEnhancedFramer(bytes.NewBuffer(stream.Bytes()))
	reader.maxPayloadBytes = 2
	if _, err := reader.ReadFrame(); err == nil {
		t.Fatalf("expected frame size error")
	}
}
