package framing

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// A length smaller than the header must be reported as an error, not a panic.
func TestReadFrame_LengthShorterThanHeader(t *testing.T) {
	for _, length := range []uint32{0, 1, FrameHeaderSize - 1} {
		header := make([]byte, FrameHeaderSize)
		header[0], header[1] = MagicByte1, MagicByte2
		binary.BigEndian.PutUint32(header[2:6], length)

		if _, err := NewEnhancedFramer(bytes.NewBuffer(header)).ReadFrame(); err == nil {
			t.Errorf("length %d: expected an error", length)
		}
	}
}

func TestReadMessage_MaxUint32Length(t *testing.T) {
	buf := bytes.NewBuffer([]byte{0xff, 0xff, 0xff, 0xff})
	if _, err := NewFramer(buf).ReadMessage(); err == nil {
		t.Error("expected an error for an oversized length")
	}
}

func FuzzReadFrame(f *testing.F) {
	f.Add(NewFrame(7, []byte("payload")).Marshal())
	f.Add([]byte{MagicByte1, MagicByte2, 0, 0, 0, 1})
	f.Fuzz(func(_ *testing.T, data []byte) {
		_, _ = NewEnhancedFramer(bytes.NewBuffer(data)).ReadFrame()
		_, _ = NewFramer(bytes.NewBuffer(data)).ReadMessage()
	})
}
