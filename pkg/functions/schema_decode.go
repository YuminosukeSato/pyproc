package functions

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

func decodeValue(raw []byte, output any) error {
	dest := reflect.ValueOf(output)
	if dest.Kind() != reflect.Pointer || dest.IsNil() {
		return &ValueError{"$", "non-nil output pointer", "invalid destination"}
	}
	s, err := schemaFor(dest.Elem().Type())
	if err != nil {
		return err
	}
	d := &valueDecoder{json.NewDecoder(bytes.NewReader(raw)), raw}
	d.UseNumber()
	tok, err := d.readToken("$")
	if err != nil {
		return err
	}
	// Decode into a fresh value so a failed check never publishes a partial result.
	v := reflect.New(dest.Elem().Type()).Elem()
	if err = s.decode(d, tok, v, "$"); err != nil {
		return err
	}
	if _, err = d.Token(); err != io.EOF {
		return &ValueError{"$", "one value", "trailing data"}
	}
	dest.Elem().Set(v)
	return nil
}

type valueDecoder struct {
	*json.Decoder
	raw []byte
}

func (d *valueDecoder) readToken(path string) (json.Token, error) {
	start := d.InputOffset()
	tok, err := d.Token()
	if err != nil {
		return nil, &ValueError{path, "JSON", "invalid"}
	}
	if text, ok := tok.(string); ok && strings.ContainsRune(text, utf8.RuneError) && !validUnicode(d.raw[start:d.InputOffset()]) {
		return nil, &ValueError{path, "string", "invalid Unicode"}
	}
	return tok, nil
}

// encoding/json replaces malformed UTF-8 and unpaired UTF-16 escapes with
// U+FFFD. Reject them before that replacement becomes indistinguishable
// from a legitimate U+FFFD. The JSON decoder checks other escape syntax.
func validUnicode(raw []byte) bool {
	if !utf8.Valid(raw) {
		return false
	}
	high := false
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			if high {
				return false
			}
			continue
		}
		if i+6 > len(raw) || raw[i+1] != 'u' {
			if high {
				return false
			}
			i++
			continue
		}
		u, err := strconv.ParseUint(string(raw[i+2:i+6]), 16, 16)
		if err != nil {
			return false
		}
		low := u >= 0xdc00 && u <= 0xdfff
		if high != low {
			return false
		}
		high = u >= 0xd800 && u <= 0xdbff
		i += 5
	}
	return !high
}

// Read object members as tokens so duplicate names, case and number syntax
// are still available when checking the destination type.
func (s schema) decode(d *valueDecoder, tok json.Token, v reflect.Value, path string) error {
	mismatch := &ValueError{path, s.Kind, "null"}
	switch x := tok.(type) {
	case string:
		if v.Kind() == reflect.String {
			v.SetString(x)
			return nil
		}
		mismatch.Actual = "string"
	case bool:
		if v.Kind() == reflect.Bool {
			v.SetBool(x)
			return nil
		}
		mismatch.Actual = "bool"
	case json.Number:
		return s.decodeNumber(x.String(), v, path)
	case json.Delim:
		switch x {
		case '[':
			if v.Kind() == reflect.Slice || v.Kind() == reflect.Array {
				return s.decodeList(d, v, path)
			}
			mismatch.Actual = "list"
		case '{':
			if v.Kind() == reflect.Struct || v.Kind() == reflect.Map {
				return s.decodeObject(d, v, path)
			}
			mismatch.Actual = "dict"
		}
	}
	return mismatch
}

func (s schema) decodeNumber(text string, v reflect.Value, path string) error {
	if strings.ContainsAny(text, ".eE") {
		if v.Kind() != reflect.Float64 {
			return &ValueError{path, s.Kind, "float"}
		}
		n, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return &ValueError{path, s.Kind, "non-finite float"}
		}
		v.SetFloat(n)
		return nil
	}
	switch v.Kind() {
	case reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(text, 10, v.Type().Bits())
		if err != nil {
			return &ValueError{path, s.Kind, "out-of-range int"}
		}
		v.SetInt(n)
	case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if text == "-0" {
			text = "0"
		}
		n, err := strconv.ParseUint(text, 10, v.Type().Bits())
		if err != nil {
			return &ValueError{path, s.Kind, "out-of-range int"}
		}
		v.SetUint(n)
	default:
		return &ValueError{path, s.Kind, "int"}
	}
	return nil
}

func (s schema) decodeList(d *valueDecoder, v reflect.Value, path string) error {
	if v.Kind() == reflect.Slice {
		v.Set(reflect.MakeSlice(v.Type(), 0, 0))
	}
	i := 0
	for d.More() {
		if v.Kind() == reflect.Slice {
			v.Set(reflect.Append(v, reflect.Zero(v.Type().Elem())))
		} else if i >= v.Len() {
			return &ValueError{path, s.Kind, "too many elements"}
		}
		itemPath := path + "[" + strconv.Itoa(i) + "]"
		tok, err := d.readToken(itemPath)
		if err != nil {
			return err
		}
		if err = s.Elem.decode(d, tok, v.Index(i), itemPath); err != nil {
			return err
		}
		i++
	}
	if closeToken, err := d.Token(); err != nil || closeToken != json.Delim(']') {
		return &ValueError{path, s.Kind, "invalid JSON"}
	}
	if i != v.Len() {
		return &ValueError{path, s.Kind, "too few elements"}
	}
	return nil
}

func (s schema) decodeObject(d *valueDecoder, v reflect.Value, path string) error {
	if v.Kind() == reflect.Map {
		v.Set(reflect.MakeMap(v.Type()))
	}
	fields := make(map[string]int, len(s.Fields))
	for i, f := range s.Fields {
		fields[f.Name] = i
	}
	seen := make(map[string]bool, len(s.Fields))
	for d.More() {
		k, err := d.readToken(path + ".*")
		if err != nil {
			return err
		}
		key, ok := k.(string)
		if !ok {
			return &ValueError{path, s.Kind, "invalid JSON"}
		}
		if seen[key] {
			return &ValueError{path, "unique keys", "duplicate key"}
		}
		seen[key] = true
		itemPath := path + ".*"
		i, known := fields[key]
		if v.Kind() == reflect.Struct {
			if !known {
				return &ValueError{path, "declared fields", "unknown field"}
			}
			itemPath = path + "." + key
		}
		tok, err := d.readToken(itemPath)
		if err != nil {
			return err
		}
		if v.Kind() == reflect.Map {
			item := reflect.New(v.Type().Elem()).Elem()
			if err = s.Elem.decode(d, tok, item, itemPath); err != nil {
				return err
			}
			v.SetMapIndex(reflect.ValueOf(key).Convert(v.Type().Key()), item)
			continue
		}
		f := s.Fields[i]
		value := v.Field(i)
		if f.Optional || f.Nullable {
			inner, state := value.Addr().Interface().(optionalField).optionalParts()
			if tok == nil && f.Nullable {
				*state = null
				continue
			}
			*state = present
			value = inner
		}
		if err = f.Type.decode(d, tok, value, itemPath); err != nil {
			return err
		}
	}
	if closeToken, err := d.Token(); err != nil || closeToken != json.Delim('}') {
		return &ValueError{path, s.Kind, "invalid JSON"}
	}
	for _, f := range s.Fields {
		if !f.Optional && !seen[f.Name] {
			return &ValueError{path + "." + f.Name, f.Type.Kind, "missing"}
		}
	}
	return nil
}
