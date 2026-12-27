package pyproctest_test

import (
	"errors"
	"github.com/YuminosukeSato/pyproc/pkg/pyproctest"
	"strconv"
	"testing"
)

func TestDirections(t *testing.T) {
	pyproctest.CheckConverter(t, func(n int64) (string, error) {
		if n < 0 {
			return "", errors.New("negative count")
		}
		return strconv.FormatInt(n, 10), nil
	}, []pyproctest.Case[int64, string]{{Input: 42, Want: "42"}, {Input: -1, WantError: true}})
	pyproctest.CheckConverter(t, func(s string) (int64, error) {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 || strconv.FormatInt(n, 10) != s {
			return 0, errors.New("invalid count")
		}
		return n, nil
	}, []pyproctest.Case[string, int64]{
		{Input: "42", Want: 42}, {Input: "0", Want: 0}, {Input: "", WantError: true},
		{Input: "042", WantError: true}, {Input: "-1", WantError: true}, {Input: "1.0", WantError: true}, {Input: "9223372036854775808", WantError: true},
	})
}
