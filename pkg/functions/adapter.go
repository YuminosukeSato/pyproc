package functions

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// Converter is an explicit, one-way transformation. It must be safe to use
// concurrently if the binding is shared across goroutines.
type Converter[From, To any] func(From) (To, error)

// Adapter binds one pair of application types to one pair of exchange types.
// Increment Version whenever the transformation rules change. Omit a converter
// only when the types on that side are identical.
type Adapter[GoIn, PyIn, PyOut, GoOut any] struct {
	ToPython   Converter[GoIn, PyIn]
	FromPython Converter[PyOut, GoOut]
	Version    string
}

var errConversion = errors.New("converter rejected value")

func converterFor[A, B any](convert Converter[A, B]) (Converter[A, B], error) {
	if convert != nil {
		if reflect.TypeFor[A]() == reflect.TypeFor[B]() {
			return nil, errors.New("identical types require no converter")
		}
		return convert, nil
	}
	if reflect.TypeFor[A]() != reflect.TypeFor[B]() {
		return nil, errors.New("different types require a converter")
	}
	// The identical type is also an exchange type. Interfaces are never valid
	// exchange types, so the assertion succeeds even for typed nil containers.
	return func(v A) (B, error) { return any(v).(B), nil }, nil
}

// Adapt registers explicit conversion rules for one binding. The Python-side
// types determine the exchange contract. No conversions apply to other bindings.
func Adapt[GoIn, PyIn, PyOut, GoOut any](name string, a Adapter[GoIn, PyIn, PyOut, GoOut]) (*Function[GoIn, GoOut], error) {
	if strings.TrimSpace(a.Version) == "" {
		return nil, errors.New("adapter version is required")
	}
	spec, err := describe[GoIn, GoOut, PyIn, PyOut](name, a.Version)
	if err != nil {
		return nil, err
	}
	to, err := converterFor(a.ToPython)
	if err != nil {
		return nil, fmt.Errorf("to Python: %w", err)
	}
	from, err := converterFor(a.FromPython)
	if err != nil {
		return nil, fmt.Errorf("from Python: %w", err)
	}
	return &Function[GoIn, GoOut]{
		spec: spec,
		encode: func(input GoIn) ([]byte, error) {
			wire, err := to(input)
			if err != nil {
				return nil, errConversion
			}
			return encodeValue(wire)
		},
		decode: func(data []byte) (GoOut, error) {
			var zero GoOut
			wire, err := decodeAs[PyOut](data)
			if err != nil {
				return zero, err
			}
			value, err := from(wire)
			if err != nil {
				return zero, errConversion
			}
			return value, nil
		},
	}, nil
}
