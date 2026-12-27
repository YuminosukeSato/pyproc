package counts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/YuminosukeSato/pyproc/pkg/functions"
	"github.com/YuminosukeSato/pyproc/pkg/pyproctest"
)

func TestGeneratedFileIsCurrent(t *testing.T) {
	var dst bytes.Buffer
	w := functions.Wrapper{Package: "counts", Name: "Count", Binding: "CountBinding", Input: "int64", Output: "int64"}
	if err := functions.Generate(&dst, w, CountBinding); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile("count_gen.go")
	if err != nil || !bytes.Equal(src, dst.Bytes()) {
		t.Fatal("run go generate ./examples/functions")
	}
}

func TestCountRules(t *testing.T) {
	pyproctest.CheckConverter(t, formatCount, []pyproctest.Case[int64, string]{{Input: 42, Want: "42"}, {Input: -1, WantError: true}})
	pyproctest.CheckConverter(t, parseCount, []pyproctest.Case[string, int64]{
		{Input: "42", Want: 42}, {Input: "0", Want: 0}, {Input: "042", WantError: true}, {Input: "42.0", WantError: true}, {Input: "9223372036854775808", WantError: true},
	})
}

func open(t *testing.T, opts functions.Options, binding functions.Definition) *functions.Client {
	t.Helper()
	c, err := functions.Open(t.Context(), opts, binding)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	return c
}

type call func(context.Context, functions.Caller, int64) (int64, error)

func checkCounts(t *testing.T, opts functions.Options) {
	t.Helper()
	// Compare Python's own result with the value before Go output conversion.
	raw, err := functions.New[string, string]("counts.echo")
	if err != nil {
		t.Fatal(err)
	}
	wire := open(t, opts, raw)
	values := []int64{0, 42, 9007199254740993, math.MaxInt64}
	for _, n := range values {
		s, err := formatCount(n)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), opts.Python, "-B", "-c", "import counts, json, sys; print(json.dumps(counts.echo(sys.argv[1])))", s)
		cmd.Dir = opts.Root
		data, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		var expected string
		if err := json.Unmarshal(data, &expected); err != nil {
			t.Fatal(err)
		}
		got, err := raw.Call(t.Context(), wire, s)
		if err != nil || got != expected || expected != s {
			t.Fatalf("Python exchange mismatch for %d: %v", n, err)
		}
	}
	if err := wire.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		c := open(t, opts, CountBinding)
		for _, invoke := range []call{CountBinding.Call, Count} {
			for _, n := range values {
				got, err := invoke(t.Context(), c, n)
				if err != nil || got != n {
					t.Fatalf("got %d for %d: %v", got, n, err)
				}
			}
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnixParity(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "counts.py"), []byte("def echo(value): return value\n"), 0400); err != nil {
		t.Fatal(err)
	}
	checkCounts(t, functions.Options{Root: root, Python: "python3"})
}

func TestUnixErrorStages(t *testing.T) {
	root := t.TempDir()
	const source = `calls = 0
def echo(value):
    global calls
    calls += 1
    if value == "0":
        return str(calls)
    if value == "1":
        return 42
    return "42.0"
`
	if err := os.WriteFile(filepath.Join(root, "counts.py"), []byte(source), 0400); err != nil {
		t.Fatal(err)
	}
	for _, invoke := range []call{CountBinding.Call, Count} {
		c := open(t, functions.Options{Root: root}, CountBinding)
		for _, tc := range []struct {
			n     int64
			stage string
		}{{-1, "to_python"}, {1, "output"}, {2, "from_python"}} {
			_, err := invoke(t.Context(), c, tc.n)
			var failure *functions.CallError
			if !errors.As(err, &failure) || failure.Stage != tc.stage {
				t.Fatalf("want %s, got %v", tc.stage, err)
			}
		}
		// The two post-dispatch failures and this probe each execute exactly once.
		if n, err := invoke(t.Context(), c, 0); n != 3 || err != nil {
			t.Fatalf("unexpected execution count %d %v", n, err)
		}
	}
}

func TestOfflineProject(t *testing.T) {
	opts := functions.Options{Root: os.Getenv("PYPROC_TEST_ROOT"), Python: os.Getenv("PYPROC_TEST_PYTHON"), Runtime: os.Getenv("PYPROC_TEST_RUNTIME")}
	if opts.Root == "" {
		t.Skip("run scripts/check-functions-offline.sh for the read-only environment")
	}
	if opts.Python == "" || opts.Runtime == "" {
		t.Fatal("missing isolated Python or runtime")
	}
	checkCounts(t, opts)
	checkPrice(t, opts)
}
