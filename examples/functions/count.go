// Package counts binds an existing string-based Python function to Go counts.
package counts

import (
	"errors"
	"strconv"

	"github.com/YuminosukeSato/pyproc/pkg/functions"
)

//go:generate go run ./internal/gen

// CountBinding owns both conversion rules. Regeneration never overwrites them.
var CountBinding = bindCount()

func bindCount() *functions.Function[int64, int64] {
	f, err := functions.Adapt("counts.echo", functions.Adapter[int64, string, string, int64]{
		ToPython: formatCount, FromPython: parseCount, Version: "1",
	})
	if err != nil {
		panic(err)
	}
	return f
}

func formatCount(n int64) (string, error) {
	if n < 0 {
		return "", errors.New("negative count")
	}
	return strconv.FormatInt(n, 10), nil
}

func parseCount(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 || strconv.FormatInt(n, 10) != s {
		return 0, errors.New("invalid count")
	}
	return n, nil
}
