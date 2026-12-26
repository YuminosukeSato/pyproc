// Package framing implements the 4-byte length prefixed framing protocol
// for reliable message transmission over Unix Domain Sockets.
package framing

import (
	"encoding/binary"
	"fmt"
	"io"
)

const (
	// DefaultMaxFrameSize limits the payload to 10 MiB, excluding the prefix or enhanced header.
	DefaultMaxFrameSize = 10 * 1024 * 1024
)

// Framer handles framing of messages over a stream
type Framer struct {
	stream          io.ReadWriter
	maxPayloadBytes int
	// Enhanced mode enables request ID and CRC32C
	useEnhancedHeader bool
}

// NewFramer uses the default payload limit.
func NewFramer(stream io.ReadWriter) *Framer {
	return &Framer{
		stream:            stream,
		maxPayloadBytes:   DefaultMaxFrameSize,
		useEnhancedHeader: false,
	}
}

// NewFramerWithMaxSize limits the payload to maxPayloadBytes per message.
func NewFramerWithMaxSize(stream io.ReadWriter, maxPayloadBytes int) *Framer {
	return &Framer{
		stream:            stream,
		maxPayloadBytes:   maxPayloadBytes,
		useEnhancedHeader: false,
	}
}

// NewEnhancedFramer creates a framer with request ID and CRC32C support
func NewEnhancedFramer(stream io.ReadWriter) *Framer {
	return &Framer{
		stream:            stream,
		maxPayloadBytes:   DefaultMaxFrameSize,
		useEnhancedHeader: true,
	}
}

// WriteMessage prefixes the payload with its byte count as a big-endian uint32.
func (f *Framer) WriteMessage(payload []byte) error {
	if len(payload) > f.maxPayloadBytes {
		return fmt.Errorf("message size %d exceeds max frame size %d", len(payload), f.maxPayloadBytes)
	}

	// Write length header (4 bytes, big-endian)
	lengthPrefix := make([]byte, 4)
	binary.BigEndian.PutUint32(lengthPrefix, uint32(len(payload)))

	if _, err := f.stream.Write(lengthPrefix); err != nil {
		return fmt.Errorf("failed to write frame length: %w", err)
	}

	if _, err := f.stream.Write(payload); err != nil {
		return fmt.Errorf("failed to write frame data: %w", err)
	}

	return nil
}

// WriteFrame writes an enhanced frame with request ID and CRC32C
func (f *Framer) WriteFrame(frame *Frame) error {
	if !f.useEnhancedHeader {
		// Fall back to simple message write
		return f.WriteMessage(frame.Payload)
	}

	if len(frame.Payload) > f.maxPayloadBytes {
		return fmt.Errorf("payload size %d exceeds max frame size %d", len(frame.Payload), f.maxPayloadBytes)
	}

	// Marshal the entire frame
	encodedFrame := frame.Marshal()

	// Write the complete frame
	if _, err := f.stream.Write(encodedFrame); err != nil {
		return fmt.Errorf("failed to write frame: %w", err)
	}

	return nil
}

// ReadMessage reads a framed message
func (f *Framer) ReadMessage() ([]byte, error) {
	// Read length header (4 bytes)
	lengthPrefix := make([]byte, 4)
	if _, err := io.ReadFull(f.stream, lengthPrefix); err != nil {
		if err == io.EOF {
			return nil, io.EOF
		}
		return nil, fmt.Errorf("failed to read frame length: %w", err)
	}

	// The simple prefix excludes its own four bytes.
	payloadSizeBytes := binary.BigEndian.Uint32(lengthPrefix)
	if uint64(payloadSizeBytes) > uint64(f.maxPayloadBytes) {
		return nil, fmt.Errorf("frame size %d exceeds max frame size %d", payloadSizeBytes, f.maxPayloadBytes)
	}

	payload := make([]byte, payloadSizeBytes)
	if _, err := io.ReadFull(f.stream, payload); err != nil {
		return nil, fmt.Errorf("failed to read frame data: %w", err)
	}

	return payload, nil
}

// ReadFrame reads an enhanced frame with request ID and CRC32C
func (f *Framer) ReadFrame() (*Frame, error) {
	if !f.useEnhancedHeader {
		// Fall back to simple message read
		payload, err := f.ReadMessage()
		if err != nil {
			return nil, err
		}
		// Create a simple frame with no request ID
		return &Frame{
			Payload: payload,
		}, nil
	}

	// Peek at magic bytes first
	magicBytes := make([]byte, 2)
	if _, err := io.ReadFull(f.stream, magicBytes); err != nil {
		if err == io.EOF {
			return nil, io.EOF
		}
		return nil, fmt.Errorf("failed to read magic bytes: %w", err)
	}

	// Check magic bytes
	if magicBytes[0] != MagicByte1 || magicBytes[1] != MagicByte2 {
		return nil, fmt.Errorf("invalid magic bytes: %02x%02x", magicBytes[0], magicBytes[1])
	}

	// Read the rest of the header
	remainingHeader := make([]byte, FrameHeaderSize-2) // -2 for magic bytes already read
	if _, err := io.ReadFull(f.stream, remainingHeader); err != nil {
		return nil, fmt.Errorf("failed to read frame header: %w", err)
	}

	// The enhanced length includes the entire header.
	frameSizeBytes := binary.BigEndian.Uint32(remainingHeader[0:4])
	if uint64(frameSizeBytes) > uint64(f.maxPayloadBytes)+FrameHeaderSize {
		return nil, fmt.Errorf("frame size %d exceeds max frame size %d", frameSizeBytes, f.maxPayloadBytes)
	}
	if frameSizeBytes < FrameHeaderSize {
		return nil, fmt.Errorf("frame size %d is smaller than the frame header", frameSizeBytes)
	}

	// Read payload
	payloadSizeBytes := int(frameSizeBytes) - FrameHeaderSize
	payload := make([]byte, payloadSizeBytes)
	if payloadSizeBytes > 0 {
		if _, err := io.ReadFull(f.stream, payload); err != nil {
			return nil, fmt.Errorf("failed to read frame payload: %w", err)
		}
	}

	// Reconstruct complete frame data for unmarshaling
	encodedFrame := make([]byte, frameSizeBytes)
	copy(encodedFrame[0:2], magicBytes)
	copy(encodedFrame[2:FrameHeaderSize], remainingHeader)
	if payloadSizeBytes > 0 {
		copy(encodedFrame[FrameHeaderSize:], payload)
	}

	// Unmarshal and validate
	return UnmarshalFrame(encodedFrame)
}
