package functions

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

func encodeValue(input any) ([]byte, error) {
	s, err := schemaFor(reflect.TypeOf(input))
	if err != nil {
		return nil, err
	}
	plain, err := s.encode(reflect.ValueOf(input), "$")
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(plain)
	if err != nil {
		return nil, fmt.Errorf("encode exchange value: %w", err)
	}
	return data, nil
}

// Only hand plain values to encoding/json. Methods on named Go types must
// never override the contract, and its default float encoding loses the .0.
func (s schema) encode(v reflect.Value, path string) (any, error) {
	switch v.Kind() {
	case reflect.String:
		if !utf8.ValidString(v.String()) {
			return nil, &ValueError{path, s.Kind, "invalid UTF-8"}
		}
		return v.String(), nil
	case reflect.Bool:
		return v.Bool(), nil
	case reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int(), nil
	case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return v.Uint(), nil
	case reflect.Float64:
		f := v.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, &ValueError{path, s.Kind, "non-finite float"}
		}
		number := strconv.FormatFloat(f, 'g', -1, 64)
		if !strings.ContainsAny(number, ".eE") {
			number += ".0"
		}
		return json.Number(number), nil
	case reflect.Array, reflect.Slice:
		if v.Kind() == reflect.Slice && v.IsNil() {
			return nil, &ValueError{path, s.Kind, "null"}
		}
		values := make([]any, v.Len())
		for i := range values {
			item, err := s.Elem.encode(v.Index(i), path+"["+strconv.Itoa(i)+"]")
			if err != nil {
				return nil, err
			}
			values[i] = item
		}
		return values, nil
	case reflect.Map:
		if v.IsNil() {
			return nil, &ValueError{path, s.Kind, "null"}
		}
		obj := make(map[string]any, v.Len())
		it := v.MapRange()
		for it.Next() {
			key := it.Key().String()
			if !utf8.ValidString(key) {
				return nil, &ValueError{path + ".*", "string", "invalid UTF-8"}
			}
			item, err := s.Elem.encode(it.Value(), path+".*")
			if err != nil {
				return nil, err
			}
			obj[key] = item
		}
		return obj, nil
	case reflect.Struct:
		return s.encodeStruct(v, path)
	default:
		return nil, &ValueError{path, s.Kind, v.Kind().String()}
	}
}

func (s schema) encodeStruct(v reflect.Value, path string) (map[string]any, error) {
	values := make(map[string]any, len(s.Fields))
	skippedPos := false
	for i, f := range s.Fields {
		field := v.Field(i)
		fieldPath := path + "." + f.Name
		var state = present
		if f.Optional || f.Nullable {
			// Map elements and structs passed by value are not addressable.
			copyOf := reflect.New(field.Type())
			copyOf.Elem().Set(field)
			inner, p := copyOf.Interface().(optionalField).optionalParts()
			field, state = inner, *p
		}
		if state == omitted {
			if !f.Optional {
				return nil, &ValueError{fieldPath, f.Type.Kind, "missing"}
			}
			skippedPos = skippedPos || f.Positional
			continue
		}
		if f.Positional && skippedPos {
			return nil, &ValueError{fieldPath, "contiguous positional arguments", "omitted predecessor"}
		}
		if state == null {
			if !f.Nullable {
				return nil, &ValueError{fieldPath, f.Type.Kind, "null"}
			}
			values[f.Name] = nil
			continue
		}
		value, err := f.Type.encode(field, fieldPath)
		if err != nil {
			return nil, err
		}
		values[f.Name] = value
	}
	return values, nil
}
