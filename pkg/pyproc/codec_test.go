package pyproc

import (
	"reflect"
	"testing"
)

func TestGetJSONCodecType(t *testing.T) {
	t.Run("DefaultCodec", func(t *testing.T) {
		codecName := GetJSONCodecType()
		// Should be one of the valid JSON codec types
		supportedJSONCodecs := map[string]bool{
			"json-stdlib":    true,
			"json-goccy":     true,
			"json-segmentio": true,
		}
		if !supportedJSONCodecs[codecName] {
			t.Errorf("GetJSONCodecType() = %v, want one of json-stdlib, json-goccy, or json-segmentio", codecName)
		}
	})
}

func TestJSONCodec(t *testing.T) {
	codec := &JSONCodec{}

	// Test Marshal/Unmarshal with different types
	roundTripCases := []struct {
		name  string
		input interface{}
	}{
		{
			name:  "string",
			input: "hello world",
		},
		{
			name:  "int",
			input: 42,
		},
		{
			name: "struct",
			input: struct {
				Name  string `json:"name"`
				Value int    `json:"value"`
			}{
				Name:  "test",
				Value: 123,
			},
		},
		{
			name: "map",
			input: map[string]interface{}{
				"key1": "value1",
				"key2": float64(42), // JSON unmarshals numbers as float64
				"key3": true,
			},
		},
		{
			name:  "slice",
			input: []int{1, 2, 3, 4, 5},
		},
	}

	for _, testCase := range roundTripCases {
		t.Run(testCase.name, func(t *testing.T) {
			// Marshal
			encodedValue, err := codec.Marshal(testCase.input)
			if err != nil {
				t.Fatalf("Marshal failed: %v", err)
			}

			// Unmarshal
			inputType := reflect.TypeOf(testCase.input)
			decodeTarget := reflect.New(inputType).Interface()

			if err := codec.Unmarshal(encodedValue, decodeTarget); err != nil {
				t.Fatalf("Unmarshal failed: %v", err)
			}

			// Compare
			decodedValue := reflect.ValueOf(decodeTarget).Elem().Interface()
			if !reflect.DeepEqual(testCase.input, decodedValue) {
				t.Errorf("Round-trip failed: got %v, want %v", decodedValue, testCase.input)
			}
		})
	}
}

func TestMessagePackCodec(t *testing.T) {
	codec := &MessagePackCodec{}

	// Test Marshal/Unmarshal with different types
	roundTripCases := []struct {
		name  string
		input interface{}
	}{
		{
			name:  "string",
			input: "hello msgpack",
		},
		{
			name:  "int",
			input: 256,
		},
		{
			name: "map",
			input: map[string]interface{}{
				"msgpack": true,
				"fast":    "yes",
				"size":    int64(100), // MessagePack unmarshals integers as int64
			},
		},
		{
			name:  "slice",
			input: []string{"a", "b", "c"},
		},
		{
			name:  "bytes",
			input: []byte{0x01, 0x02, 0x03, 0x04},
		},
	}

	for _, testCase := range roundTripCases {
		t.Run(testCase.name, func(t *testing.T) {
			// Marshal
			encodedValue, err := codec.Marshal(testCase.input)
			if err != nil {
				t.Fatalf("Marshal failed: %v", err)
			}

			// Unmarshal
			inputType := reflect.TypeOf(testCase.input)
			decodeTarget := reflect.New(inputType).Interface()

			if err := codec.Unmarshal(encodedValue, decodeTarget); err != nil {
				t.Fatalf("Unmarshal failed: %v", err)
			}

			// Compare
			decodedValue := reflect.ValueOf(decodeTarget).Elem().Interface()
			if !reflect.DeepEqual(testCase.input, decodedValue) {
				t.Errorf("Round-trip failed: got %v, want %v", decodedValue, testCase.input)
			}
		})
	}
}

func TestNewCodec(t *testing.T) {
	// Get the actual JSON codec name at runtime
	jsonCodecName := (&JSONCodec{}).Name()

	codecCases := []struct {
		name      string
		codecType CodecType
		wantName  string
		wantErr   bool
	}{
		{
			name:      "JSON",
			codecType: CodecJSON,
			wantName:  jsonCodecName, // Will be json-stdlib, json-goccy, or json-segmentio
			wantErr:   false,
		},
		{
			name:      "MessagePack",
			codecType: CodecMessagePack,
			wantName:  "msgpack",
			wantErr:   false,
		},
		{
			name:      "Default (empty string)",
			codecType: "",
			wantName:  jsonCodecName,
			wantErr:   false,
		},
		{
			name:      "Protobuf (not implemented)",
			codecType: CodecProtobuf,
			wantName:  "",
			wantErr:   true,
		},
		{
			name:      "Unknown",
			codecType: "unknown",
			wantName:  "",
			wantErr:   true,
		},
	}

	for _, testCase := range codecCases {
		t.Run(testCase.name, func(t *testing.T) {
			codec, err := NewCodec(testCase.codecType)
			if (err != nil) != testCase.wantErr {
				t.Errorf("NewCodec() error = %v, wantErr %v", err, testCase.wantErr)
				return
			}
			if !testCase.wantErr && codec.Name() != testCase.wantName {
				t.Errorf("NewCodec() codec name = %v, want %v", codec.Name(), testCase.wantName)
			}
		})
	}
}

func BenchmarkJSONCodec(b *testing.B) {
	codec := &JSONCodec{}
	request := map[string]interface{}{
		"method": "predict",
		"params": map[string]interface{}{
			"input": "test data",
			"count": 100,
		},
	}

	b.Run("Marshal", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, err := codec.Marshal(request)
			if err != nil {
				b.Fatal(err)
			}
		}
	})

	encodedRequest, _ := codec.Marshal(request)
	b.Run("Unmarshal", func(b *testing.B) {
		var decodedRequest map[string]interface{}
		for i := 0; i < b.N; i++ {
			err := codec.Unmarshal(encodedRequest, &decodedRequest)
			if err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkMessagePackCodec(b *testing.B) {
	codec := &MessagePackCodec{}
	request := map[string]interface{}{
		"method": "predict",
		"params": map[string]interface{}{
			"input": "test data",
			"count": 100,
		},
	}

	b.Run("Marshal", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, err := codec.Marshal(request)
			if err != nil {
				b.Fatal(err)
			}
		}
	})

	encodedRequest, _ := codec.Marshal(request)
	b.Run("Unmarshal", func(b *testing.B) {
		var decodedRequest map[string]interface{}
		for i := 0; i < b.N; i++ {
			err := codec.Unmarshal(encodedRequest, &decodedRequest)
			if err != nil {
				b.Fatal(err)
			}
		}
	})
}
