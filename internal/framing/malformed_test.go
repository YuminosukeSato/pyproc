package framing

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// A length smaller than the header must be reported as an error, not a panic.
func TestReadFrame_LengthShorterThanHeader(t *testing.T) {
	for _, declaredFrameSize := range []uint32{0, 1, FrameHeaderSize - 1} {
		frameHeader := make([]byte, FrameHeaderSize)
		frameHeader[0], frameHeader[1] = MagicByte1, MagicByte2
		binary.BigEndian.PutUint32(frameHeader[2:6], declaredFrameSize)

		if _, err := NewEnhancedFramer(bytes.NewBuffer(frameHeader)).ReadFrame(); err == nil {
			t.Errorf("length %d: expected an error", declaredFrameSize)
		}
	}
}

func TestReadMessage_MaxUint32Length(t *testing.T) {
	lengthPrefix := bytes.NewBuffer([]byte{0xff, 0xff, 0xff, 0xff})
	if _, err := NewFramer(lengthPrefix).ReadMessage(); err == nil {
		t.Error("expected an error for an oversized length")
	}
}

func FuzzReadFrame(f *testing.F) {
	f.Add(NewFrame(7, []byte("payload")).Marshal())
	f.Add([]byte{MagicByte1, MagicByte2, 0, 0, 0, 1})
	f.Fuzz(func(_ *testing.T, inputBytes []byte) {
		_, _ = NewEnhancedFramer(bytes.NewBuffer(inputBytes)).ReadFrame()
		_, _ = NewFramer(bytes.NewBuffer(inputBytes)).ReadMessage()
	})
}
