// Package pyproctest checks Go converters without a Python installation.
package pyproctest

import (
	"reflect"
	"testing"
)

// Case specifies an expected conversion result or an expected rejection.
type Case[From, To any] struct {
	Input     From
	Want      To
	WantError bool
}

// CheckConverter runs independent examples for one direction. It compares
// successful results with reflect.DeepEqual and never prints application data.
func CheckConverter[From, To any](t testing.TB, convert func(From) (To, error), cases []Case[From, To]) {
	t.Helper()
	if convert == nil || len(cases) == 0 {
		t.Fatal("provide a converter and at least one case")
	}
	for i, tc := range cases {
		got, err := convert(tc.Input)
		if (err != nil) != tc.WantError {
			t.Errorf("case %d: expected error = %v, got error = %v", i, tc.WantError, err != nil)
			continue
		}
		if err == nil && !reflect.DeepEqual(got, tc.Want) {
			t.Errorf("case %d: result differs from expected value", i)
		}
	}
}
