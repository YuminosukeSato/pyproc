package functions

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestSchemaManifest(t *testing.T) {
	type input struct {
		Price float64          `py:"price,pos"`
		Note  Optional[string] `py:"note,optional,nullable"`
		Data  [0]struct{}
	}
	s, err := schemaFor(reflect.TypeFor[input]())
	if err != nil {
		t.Fatal(err)
	}
	verifySchemaJSON(t, s, []byte(`{"kind":"struct","fields":[
        {"name":"price","type":{"kind":"float64"},"positional":true},
        {"name":"note","type":{"kind":"string"},"optional":true,"nullable":true},
        {"name":"Data","type":{"kind":"array","length":0,"elem":{"kind":"struct","fields":[]}}}
    ]}`))
}

func verifySchemaJSON(t *testing.T, s schema, want []byte) {
	t.Helper()
	encoded, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if err = json.Unmarshal(encoded, &a); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(want, &b); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("manifest %s, want %s", encoded, want)
	}
}

func TestSchemaRejectsUnsupportedTypes(t *testing.T) {
	type node struct{ Children []node }
	for _, typ := range []reflect.Type{
		nil, reflect.TypeFor[int](), reflect.TypeFor[uint](), reflect.TypeFor[uintptr](),
		reflect.TypeFor[float32](), reflect.TypeFor[any](), reflect.TypeFor[[]byte](),
		reflect.TypeFor[*bool](), reflect.TypeFor[map[int64]string](), reflect.TypeFor[node](),
		reflect.TypeFor[struct{ hidden bool }](),
		reflect.TypeFor[struct {
			A bool   `py:"x"`
			B string `py:"x"`
		}](),
		reflect.TypeFor[struct {
			A bool `py:"x,omitzero"`
		}](),
		reflect.TypeFor[struct {
			A bool `py:"x,pos,pos"`
		}](),
		reflect.TypeFor[struct {
			A bool `py:"x,optional"`
		}](),
		reflect.TypeFor[struct{ A Optional[bool] }](),
		reflect.TypeFor[Optional[string]](),
		reflect.TypeFor[struct {
			A Optional[any] `py:"a,optional"`
		}](),
		reflect.TypeFor[[]struct {
			Price float64 `py:"price,pos"`
		}](),
	} {
		if _, err := schemaFor(typ); err == nil {
			t.Errorf("accepted %v", typ)
		}
	}
}

func TestValueSharedCases(t *testing.T) {
	data, err := os.ReadFile("testdata/values.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Schema  json.RawMessage
		Payload string
		Valid   bool
	}
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	types := map[string]any{
		"int8": int8(0), "int16": int16(0), "int32": int32(0), "int64": int64(0),
		"uint8": uint8(0), "uint16": uint16(0), "uint32": uint32(0), "uint64": uint64(0),
		"bool": false, "string": "", "float64": 0.0, "array": [2]int16{}, "map": map[string][]int32{},
		"struct": struct {
			Count int64          `py:"count"`
			Flag  Optional[bool] `py:"flag,optional,nullable"`
		}{},
	}
	for _, tc := range cases {
		var dataType struct{ Kind string }
		if err = json.Unmarshal(tc.Schema, &dataType); err != nil {
			t.Fatal(err)
		}
		t.Run(dataType.Kind+"/"+tc.Payload, func(t *testing.T) {
			typ := reflect.TypeOf(types[dataType.Kind])
			s, err := schemaFor(typ)
			if err != nil {
				t.Fatal(err)
			}
			verifySchemaJSON(t, s, tc.Schema)
			value := reflect.New(typ)
			err = decodeValue([]byte(tc.Payload), value.Interface())
			if !tc.Valid {
				var ve *ValueError
				if !errors.As(err, &ve) {
					t.Fatalf("want ValueError, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, err := encodeValue(value.Elem().Interface())
			if err != nil {
				t.Fatal(err)
			}
			again := reflect.New(typ)
			if err = decodeValue(raw, again.Interface()); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(value.Interface(), again.Interface()) {
				t.Fatalf("changed after roundtrip: %s", raw)
			}
		})
	}
}

func TestValueExactWireTypes(t *testing.T) {
	for _, tc := range []struct {
		v    any
		wire string
	}{
		{int64(math.MinInt64), "-9223372036854775808"}, {uint64(math.MaxUint64), "18446744073709551615"},
		{int64(9007199254740993), "9007199254740993"}, {1.0, "1.0"}, {math.Copysign(0, -1), "-0.0"},
		{[]bool{}, "[]"}, {map[string]bool{}, "{}"}, {[2]uint8{0, 255}, "[0,255]"},
	} {
		raw, err := encodeValue(tc.v)
		if err != nil || string(raw) != tc.wire {
			t.Errorf("%v encoded as %s, %v", tc.v, raw, err)
		}
	}
}

func TestValueOptionalAndNullable(t *testing.T) {
	type row struct {
		Note     Optional[string]  `py:"note,nullable"`
		Discount Optional[float64] `py:"discount,optional"`
	}
	for _, tc := range []struct {
		v    row
		wire string
	}{
		{row{Note: Null[string]()}, `{"note":null}`},
		{row{Note: Some(""), Discount: Some(0.0)}, `{"discount":0.0,"note":""}`},
	} {
		raw, err := encodeValue(tc.v)
		if err != nil || string(raw) != tc.wire {
			t.Fatalf("got %s, %v", raw, err)
		}
		out := row{Discount: Some(1.0)}
		if err = decodeValue(raw, &out); err != nil || out != tc.v {
			t.Fatalf("decoded %#v, %v", out, err)
		}
		_, ok := out.Discount.Get()
		if ok == out.Note.IsNull() {
			t.Fatalf("inconsistent states: %#v", out)
		}
	}
	for _, input := range []row{{}, {Note: Some(""), Discount: Null[float64]()}} {
		if _, err := encodeValue(input); err == nil {
			t.Errorf("accepted %#v", input)
		}
	}
	for _, wire := range []string{`{}`, `{"note":null,"discount":null}`} {
		if err := decodeValue([]byte(wire), new(row)); err == nil {
			t.Errorf("accepted %s", wire)
		}
	}
	type args struct {
		A Optional[bool] `py:"a,pos,optional"`
		B Optional[bool] `py:"b,pos,optional"`
	}
	if _, err := encodeValue(args{B: Some(true)}); err == nil {
		t.Fatal("accepted positional argument after omission")
	}
}

func TestValueRejectsInvalidInputs(t *testing.T) {
	for _, v := range []any{
		nil, math.NaN(), math.Inf(1), math.Inf(-1), "\xff", []bool(nil), map[string]string(nil),
		map[string]string{"\xff": "ok"}, []map[string]float64{{"secret": math.NaN()}},
	} {
		var ve *ValueError
		if _, err := encodeValue(v); !errors.As(err, &ve) || strings.Contains(err.Error(), "secret") {
			t.Errorf("got %v for %T", err, v)
		}
	}
	for _, wire := range []string{"\"\xff\"", `"ok" true`, `"ok"bad`, `"unterminated`, `"" "`} {
		if err := decodeValue([]byte(wire), new(string)); err == nil {
			t.Errorf("accepted %s", wire)
		}
	}
}

func TestValueNestedErrorDoesNotLeakOrCommit(t *testing.T) {
	type item struct {
		Count int64 `py:"count"`
	}
	type invoice struct {
		Items []item `py:"items"`
	}
	out := invoice{Items: []item{{Count: 100}}}
	err := decodeValue([]byte(`{"items":[{"count":1},{"count":2},{"count":true}]}`), &out)
	var ve *ValueError
	if !errors.As(err, &ve) || ve.Path != "$.items[2].count" || ve.Expected != "int64" || ve.Actual != "bool" {
		t.Fatalf("incomplete error: %#v", err)
	}
	if !reflect.DeepEqual(out, invoice{Items: []item{{Count: 100}}}) {
		t.Fatal("partial result committed")
	}
	for _, dest := range []any{new(invoice), new(map[string]int64)} {
		err = decodeValue([]byte(`{"secret":"secret"}`), dest)
		if !errors.As(err, &ve) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("unsafe error: %v", err)
		}
	}
}

func TestValueUnicodeErrorPath(t *testing.T) {
	type words struct {
		Items []string `py:"items"`
	}
	for _, payload := range []string{`{"items":["ok","\ud800"]}`, "{\"items\":[\"ok\",\"\xff\"]}"} {
		var ve *ValueError
		err := decodeValue([]byte(payload), new(words))
		if !errors.As(err, &ve) || ve.Path != "$.items[1]" || ve.Expected != "string" {
			t.Errorf("lost invalid Unicode location: %v", err)
		}
	}
	var value words
	if err := decodeValue([]byte(`{"items":["�","\ufffd"]}`), &value); err != nil || !reflect.DeepEqual(value.Items, []string{"�", "�"}) {
		t.Fatalf("valid replacement characters rejected: %#v %v", value, err)
	}
}

func BenchmarkValueRoundTrip(b *testing.B) {
	type price struct {
		Price    float64           `py:"price,pos"`
		Discount Optional[float64] `py:"discount,optional"`
	}
	input := price{Price: 1000.0, Discount: Some(0.2)}
	var output price
	b.ReportAllocs()
	for b.Loop() {
		data, err := encodeValue(input)
		if err != nil {
			b.Fatal(err)
		}
		if err = decodeValue(data, &output); err != nil {
			b.Fatal(err)
		}
	}
	if output != input {
		b.Fatal("round trip changed the price")
	}
}
