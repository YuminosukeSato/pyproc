package functions

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func formatCount(n int64) (string, error) {
	if n < 0 {
		return "", errors.New("private info")
	}
	return strconv.FormatInt(n, 10), nil
}

func parseCount(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 || strconv.FormatInt(n, 10) != s {
		return 0, errors.New("private info")
	}
	return n, nil
}

func countAdapter() Adapter[int64, string, string, int64] {
	return Adapter[int64, string, string, int64]{ToPython: formatCount, FromPython: parseCount, Version: "1"}
}

func TestAdaptStages(t *testing.T) {
	f, err := Adapt("counts.echo", countAdapter())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	response := `"42"`
	c := fakeCaller(func(_ context.Context, r request) (reply, error) {
		calls++
		if r.Payload != `"42"` {
			t.Fatalf("payload %s", r.Payload)
		}
		return reply{RequestID: r.RequestID, ID: r.ID, Payload: response}, nil
	})
	_, err = f.Call(t.Context(), c, -1)
	if stageError(t, err, "to_python").MayHaveExecuted() || calls != 0 {
		t.Fatal("bad input reached caller")
	}
	got, err := f.Call(t.Context(), c, 42)
	if got != 42 || err != nil || calls != 1 {
		t.Fatalf("got %v, %v (%d calls)", got, err, calls)
	}
	for _, check := range []struct{ payload, stage string }{{"42", "output"}, {`"042"`, "from_python"}, {`"42.0"`, "from_python"}, {`"9223372036854775808"`, "from_python"}} {
		before := calls
		response = check.payload
		_, err = f.Call(t.Context(), c, 42)
		if !stageError(t, err, check.stage).MayHaveExecuted() || calls != before+1 {
			t.Fatalf("unexpected dispatch count %d", calls)
		}
	}
	direct := mustNew[int64, int64](t, "counts.echo")
	if f.ID() == direct.ID() {
		t.Fatal("direct and adapted definitions must differ")
	}
	_, err = f.Call(t.Context(), &Client{ids: map[string]string{"counts.echo": direct.ID()}}, 42)
	_ = stageError(t, err, "contract")
}

func TestAdaptValidation(t *testing.T) {
	for i := 0; i < 3; i++ {
		a := countAdapter()
		switch i {
		case 0:
			a.FromPython = nil
		case 1:
			a.ToPython = nil
		case 2:
			a.Version = ""
		}
		if _, err := Adapt("counts.echo", a); err == nil {
			t.Fatalf("accepted invalid adapter %d", i)
		}
	}
	f, err := Adapt("counts.echo", Adapter[int64, int64, string, int64]{FromPython: parseCount, Version: "1"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.Call(t.Context(), fakeCaller(func(_ context.Context, r request) (reply, error) {
		if r.Payload != "42" {
			t.Fatalf("unexpected identity %s", r.Payload)
		}
		return reply{RequestID: r.RequestID, ID: r.ID, Payload: `"42"`}, nil
	}), 42)
	if err != nil || got != 42 {
		t.Fatalf("%d %v", got, err)
	}
}

func TestConverterDirectionCompiles(t *testing.T) {
	dir := t.TempDir()
	for _, wrong := range []bool{false, true} {
		code := `package compilecheck
import "github.com/YuminosukeSato/pyproc/pkg/functions"
var _ = functions.Adapter[int64, string, string, int64]{FromPython: func(string) (int64, error) { return 0, nil }}
`
		if wrong {
			code = strings.Replace(code, "func(string)", "func(int64)", 1)
		}
		file := filepath.Join(dir, "check.go")
		if err := os.WriteFile(file, []byte(code), 0600); err != nil {
			t.Fatal(err)
		}
		output, err := exec.CommandContext(t.Context(), "go", "build", "-o", filepath.Join(dir, "check.a"), file).CombinedOutput()
		if (!wrong && err != nil) || (wrong && (err == nil || !strings.Contains(string(output), "cannot use"))) {
			t.Fatalf("wrong %v error %v %s", wrong, err, output)
		}
	}
}

func FuzzCountRoundTrip(f *testing.F) {
	for _, n := range []int64{-1, 0, 42, 9007199254740993, math.MaxInt64} {
		f.Add(n)
	}
	f.Fuzz(func(t *testing.T, n int64) {
		s, err := formatCount(n)
		if n < 0 {
			if err == nil {
				t.Fatal("negative count")
			}
			return
		}
		got, parseErr := parseCount(s)
		if err != nil || parseErr != nil || n != got {
			t.Fatal("lossy conversion")
		}
	})
}

func TestAdaptPreflight(t *testing.T) {
	f, err := Adapt("counts.echo", countAdapter())
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Call(t.Context(), &Client{}, -1)
	_ = stageError(t, err, "contract")
}

func TestAdaptSameTypes(t *testing.T) {
	_, err := Adapt("counts.echo", Adapter[int64, int64, string, int64]{
		ToPython:   func(n int64) (int64, error) { return n + 1, nil },
		FromPython: parseCount, Version: "1",
	})
	if err == nil {
		t.Fatal("same type must use identity")
	}
}
