package functions

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"unicode/utf8"
)

// Optional distinguishes an omitted field (its zero value) from an explicit
// null or value. A py tag must authorize each permitted state with optional
// and/or nullable. Some(false) and Some(0) are present values.
type Optional[T any] struct {
	value T
	state presence
}

type presence uint8

const (
	omitted presence = iota
	null
	present
)

// Some supplies a value, even when v is the zero value of T.
func Some[T any](v T) Optional[T] { return Optional[T]{value: v, state: present} }

// Null supplies Python None for a nullable field.
func Null[T any]() Optional[T] { return Optional[T]{state: null} }

// Get returns the value and whether it was supplied as a non-null value.
func (o Optional[T]) Get() (T, bool) { return o.value, o.state == present }

// IsNull reports whether the field explicitly contains Python None.
func (o Optional[T]) IsNull() bool { return o.state == null }

// Keep the state private while allowing reflection to assign a decoded T.
type optionalField interface {
	optionalParts() (reflect.Value, *presence)
}

func (o *Optional[T]) optionalParts() (reflect.Value, *presence) {
	return reflect.ValueOf(&o.value).Elem(), &o.state
}

func isOptional(t reflect.Type) bool {
	if t.Kind() != reflect.Struct || !reflect.PointerTo(t).Implements(reflect.TypeFor[optionalField]()) {
		return false
	}
	// An embedded Optional can promote its method to an unrelated struct.
	for f := range t.Fields() {
		if f.Anonymous {
			return false
		}
	}
	return true
}

// ValueError identifies a contract violation without retaining input data.
// Paths use $ for the root, field names, numeric indices and .* for map keys.
type ValueError struct {
	Path     string `json:"path"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
}

func (e *ValueError) Error() string {
	return fmt.Sprintf("%s: expected %s, got %s", e.Path, e.Expected, e.Actual)
}

type schema struct {
	Kind   string        `json:"kind"`
	Elem   *schema       `json:"elem,omitempty"`
	Length *int          `json:"length,omitempty"`
	Fields []schemaField `json:"fields,omitzero"`
}

type schemaField struct {
	Name       string `json:"name"`
	Type       schema `json:"type"`
	Positional bool   `json:"positional,omitempty"`
	Optional   bool   `json:"optional,omitempty"`
	Nullable   bool   `json:"nullable,omitempty"`
}

// Only cache complete, immutable contracts. Nested types still need the
// enclosing recursion stack and stricter rules for positional fields.
var schemaCache sync.Map // reflect.Type -> schema

func schemaFor(t reflect.Type) (schema, error) {
	if cached, ok := schemaCache.Load(t); ok {
		return cached.(schema), nil
	}
	s, err := describeSchema(t, make(map[reflect.Type]bool), "$")
	if err == nil {
		schemaCache.Store(t, s)
	}
	return s, err
}

func describeSchema(t reflect.Type, stack map[reflect.Type]bool, path string) (schema, error) {
	if t == nil {
		return schema{}, &ValueError{path, "exchange type", "nil"}
	}
	if stack[t] {
		return schema{}, &ValueError{path, "acyclic type", "recursive type"}
	}
	stack[t] = true
	defer delete(stack, t)
	s := schema{Kind: t.Kind().String()}
	switch t.Kind() {
	case reflect.Bool, reflect.String,
		reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float64:
		return s, nil
	case reflect.Map, reflect.Slice, reflect.Array:
		switch t.Kind() {
		case reflect.Slice:
			// []byte is identical to []uint8. Never let it silently turn into base64.
			if t.Elem() == reflect.TypeFor[byte]() {
				return schema{}, &ValueError{path, "list", "byte slice"}
			}
			s.Kind = "list"
		case reflect.Map:
			if t.Key().Kind() != reflect.String {
				return schema{}, &ValueError{path, "string key", t.Key().Kind().String()}
			}
		case reflect.Array:
			s.Length = new(t.Len())
		}
		elem, err := describeSchema(t.Elem(), stack, path+"[*]")
		if err != nil {
			return schema{}, err
		}
		s.Elem = &elem
	case reflect.Struct:
		if isOptional(t) {
			return schema{}, &ValueError{path, "tagged struct field", "Optional"}
		}
		s.Fields = make([]schemaField, 0, t.NumField())
		names := make(map[string]bool, t.NumField())
		for f := range t.Fields() {
			field, err := describeField(f, stack, path)
			if err != nil {
				return schema{}, err
			}
			if names[field.Name] {
				return schema{}, &ValueError{path + "." + field.Name, "unique name", "duplicate name"}
			}
			names[field.Name] = true
			s.Fields = append(s.Fields, field)
		}
	default:
		return schema{}, &ValueError{path, "exchange type", s.Kind}
	}
	return s, nil
}

func describeField(f reflect.StructField, stack map[reflect.Type]bool, path string) (schemaField, error) {
	if !f.IsExported() {
		return schemaField{}, &ValueError{path + "." + f.Name, "exported field", "unexported field"}
	}
	names := strings.Split(f.Tag.Get("py"), ",")
	field := schemaField{Name: names[0]}
	if field.Name == "" {
		field.Name = f.Name
	}
	if !utf8.ValidString(field.Name) {
		return schemaField{}, &ValueError{path, "UTF-8 field name", "invalid text"}
	}
	for _, flag := range names[1:] {
		switch {
		case flag == "pos" && !field.Positional && path == "$":
			field.Positional = true
		case flag == "optional" && !field.Optional:
			field.Optional = true
		case flag == "nullable" && !field.Nullable:
			field.Nullable = true
		default:
			return schemaField{}, &ValueError{path + "." + f.Name, "valid py tag", "invalid or duplicate option"}
		}
	}
	fieldPath := path + "." + field.Name
	typ := f.Type
	if field.Optional || field.Nullable {
		if !isOptional(typ) {
			return schemaField{}, &ValueError{fieldPath, "Optional[T]", typ.Kind().String()}
		}
		value, _ := reflect.New(typ).Interface().(optionalField).optionalParts()
		typ = value.Type()
	}
	var err error
	field.Type, err = describeSchema(typ, stack, fieldPath)
	return field, err
}
