// Package functions calls allowlisted Python functions using strict Go types.
// Define each binding once with New or Adapt and pass it to Open.
package functions

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sync/atomic"
)

// Definition is a typed function that can be registered with Open.
type Definition interface{ definition() descriptor }

// Caller is a managed function runtime. Calls always use its registered contracts.
type Caller interface {
	registered(string, string) bool
	invoke(context.Context, request) (reply, error)
}

type descriptor struct {
	Name   string `json:"name"`
	ID     string `json:"id"`
	Input  schema `json:"input"`
	Output schema `json:"output"`
}

type request struct {
	RequestID uint64 `json:"request_id"`
	Name      string `json:"name"`
	ID        string `json:"id"`
	Payload   string `json:"payload"`
}

type reply struct {
	RequestID uint64 `json:"request_id"`
	ID        string `json:"id"`
	Payload   string `json:"payload"`
	Error     *struct {
		Stage string `json:"stage"`
		ValueError
	} `json:"error"`
}

// CallError identifies the stage and location of a failed call without storing its values.
// RequestID is unique within this process. It is independent of pool connection IDs.
type CallError struct {
	uncertain bool
	Function  string
	RequestID uint64
	Stage     string
	Path      string
	Expected  string
	Actual    string
	cause     error
}

func (e *CallError) Error() string {
	return fmt.Sprintf("%s request %d (%s) %s: expected %s, got %s", e.Function, e.RequestID, e.Stage, e.Path, e.Expected, e.Actual)
}

// Unwrap preserves cancellation and deadline errors for errors.Is.
func (e *CallError) Unwrap() error { return e.cause }

// MayHaveExecuted reports whether retrying could repeat side effects.
func (e *CallError) MayHaveExecuted() bool {
	if e.uncertain {
		return true
	}
	switch e.Stage {
	case "contract", "input", "to_python":
		return false
	default:
		return true
	}
}

var (
	dottedName      = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*(\.[a-zA-Z_][a-zA-Z0-9_]*)+$`)
	sequence        atomic.Uint64
	errUnregistered = errors.New("unregistered function contract")
)

// Function binds an application input and result to a Python function.
// An initialized Function can be shared across goroutines.
type Function[In, Out any] struct {
	spec   descriptor
	encode func(In) ([]byte, error)
	decode func([]byte) (Out, error)
}

func (f *Function[In, Out]) definition() descriptor {
	if f == nil {
		return descriptor{}
	}
	return f.spec
}

// ID identifies this binding and the version of its conversion rules.
func (f *Function[In, Out]) ID() string { return f.definition().ID }

// New binds a dotted module.function name. A struct supplies named parameters,
// with py:"name,pos" marking positional parameters. Other inputs pass one value.
func New[In, Out any](name string) (*Function[In, Out], error) {
	spec, err := describe[In, Out, In, Out](name, "")
	if err != nil {
		return nil, err
	}
	return &Function[In, Out]{spec: spec, encode: func(in In) ([]byte, error) { return encodeValue(in) }, decode: decodeAs[Out]}, nil
}

func decodeAs[T any](data []byte) (T, error) {
	var v T
	err := decodeValue(data, &v)
	return v, err
}

func typeName[T any]() string {
	t := reflect.TypeFor[T]()
	return t.PkgPath() + "/" + t.String()
}

func describe[I, O, WireIn, WireOut any](name, version string) (descriptor, error) {
	var spec descriptor
	if !dottedName.MatchString(name) {
		return spec, fmt.Errorf("expected a dotted module.function name")
	}
	in, err := schemaFor(reflect.TypeFor[WireIn]())
	if err != nil {
		return spec, fmt.Errorf("input schema: %w", err)
	}
	out, err := schemaFor(reflect.TypeFor[WireOut]())
	if err != nil {
		return spec, fmt.Errorf("output schema: %w", err)
	}
	spec = descriptor{Name: name, Input: in, Output: out}
	data, err := json.Marshal([]any{manifestVersion, spec, applicationLayout(reflect.TypeFor[I]()), applicationLayout(reflect.TypeFor[O]()), typeName[WireIn](), typeName[WireOut](), version})
	if err != nil {
		return descriptor{}, fmt.Errorf("identify contract: %w", err)
	}
	spec.ID = fmt.Sprintf("%x", sha256.Sum256(data))
	return spec, nil
}

// Call validates the request, invokes the registered function once and validates
// the response. A failed call returns the zero value of Out and a *CallError.
func (f *Function[In, Out]) Call(ctx context.Context, c Caller, in In) (Out, error) {
	var zero Out
	spec := f.definition()
	failure := &CallError{Function: spec.Name, RequestID: sequence.Add(1), Path: "$"}
	fail := func(stage, expected, actual string, err error) (Out, error) {
		failure.Stage, failure.Expected, failure.Actual = stage, expected, actual
		var value *ValueError
		if errors.As(err, &value) {
			failure.Path, failure.Expected, failure.Actual = value.Path, value.Expected, value.Actual
		}
		if errors.Is(err, context.Canceled) {
			failure.cause = context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) {
			failure.cause = context.DeadlineExceeded
		}
		return zero, failure
	}
	if spec.ID == "" || c == nil {
		return fail("contract", "initialized binding and caller", "missing", nil)
	}
	if !c.registered(spec.Name, spec.ID) {
		return fail("contract", "registered function", "unregistered", nil)
	}
	if err := ctx.Err(); err != nil {
		return fail("input", "active context", err.Error(), err)
	}
	data, err := f.encode(in)
	if errors.Is(err, errConversion) {
		return fail("to_python", typeName[In]()+" convertible to "+spec.Input.Kind, "conversion rejected", nil)
	}
	if err != nil {
		return fail("input", "valid input", "invalid", err)
	}
	res, err := c.invoke(ctx, request{RequestID: failure.RequestID, Name: spec.Name, ID: spec.ID, Payload: string(data)})
	if errors.Is(err, errUnregistered) {
		return fail("contract", "registered function", "unregistered", nil)
	}
	if err != nil {
		return fail("transport", "response", "unavailable", err)
	}
	if res.ID != spec.ID || res.RequestID != failure.RequestID {
		failure.uncertain = true
		return fail("contract", "matching response ID", "mismatch", nil)
	}
	if problem := res.Error; problem != nil {
		switch problem.Stage {
		case "contract", "input", "output", "execution":
			return fail(problem.Stage, "", "", &problem.ValueError)
		default:
			return fail("transport", "recognized stage", "invalid", nil)
		}
	}
	result, err := f.decode([]byte(res.Payload))
	if errors.Is(err, errConversion) {
		return fail("from_python", spec.Output.Kind+" convertible to "+typeName[Out](), "conversion rejected", nil)
	}
	if err != nil {
		return fail("output", "valid output", "invalid", err)
	}
	return result, nil
}
