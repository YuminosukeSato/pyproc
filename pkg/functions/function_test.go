package functions

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type priceInput struct {
	Price    int64           `py:"price,pos"`
	Discount Optional[int64] `py:"discount,optional,nullable"`
}

const pythonSource = `def calculate(price, /, *, discount=2):
    return price if discount is None else price - discount

def wrong(price):
    return True

def crash(price):
    raise RuntimeError("private info")

def slow(price):
    import time
    time.sleep(1)
    return price
`

func project(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "pricing.py"), []byte(pythonSource), 0400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		data, err := os.ReadFile(filepath.Join(root, "pricing.py"))
		list, listErr := os.ReadDir(root)
		if err != nil || listErr != nil || string(data) != pythonSource || len(list) != 1 {
			t.Errorf("application modified %v %v %v", list, err, listErr)
		}
		if err := os.Chmod(root, 0700); err != nil {
			t.Error(err)
		}
	})
	return root
}

func mustNew[I, O any](t *testing.T, name string) *Function[I, O] {
	t.Helper()
	f, err := New[I, O](name)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func stageError(t *testing.T, err error, stage string) *CallError {
	t.Helper()
	var e *CallError
	if !errors.As(err, &e) || e.Stage != stage || e.RequestID == 0 || e.Function == "" || strings.Contains(e.Error(), "private info") {
		t.Fatalf("want safe %s error, got %v", stage, err)
	}
	return e
}

type fakeCaller func(context.Context, request) (reply, error)

func (fakeCaller) registered(string, string) bool { return true }

func (call fakeCaller) invoke(ctx context.Context, r request) (reply, error) { return call(ctx, r) }

func TestInvalidDefinition(t *testing.T) {
	for _, name := range []string{"", "single", "pkg..fun", "/tmp/unsafe.f", "bad().f", "pkg.1name"} {
		if _, err := New[int64, int64](name); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	if _, err := New[int, int64]("a.f"); err == nil {
		t.Fatal("accepted int")
	}
	f := mustNew[int64, int64](t, "a.f")
	var nilFn *Function[int64, int64]
	for _, defs := range [][]Definition{nil, {nil}, {nilFn}, {f, f}} {
		if _, err := Open(t.Context(), Options{Root: t.TempDir()}, defs...); err == nil {
			t.Fatal("accepted invalid registry")
		}
	}
}

func TestCallRejectsMismatchAndCancellation(t *testing.T) {
	f := mustNew[float64, int64](t, "pricing.calculate")
	calls := 0
	mock := fakeCaller(func(_ context.Context, _ request) (reply, error) {
		calls++
		return reply{ID: "wrong", Payload: "1"}, nil
	})
	_, err := f.Call(t.Context(), mock, math.NaN())
	_ = stageError(t, err, "input")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = f.Call(ctx, mock, 0)
	if !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatalf("canceled %v calls %d", err, calls)
	}
	_, err = f.Call(t.Context(), mock, 1)
	if !stageError(t, err, "contract").MayHaveExecuted() {
		t.Fatal("mismatched response must not permit retry")
	}
	if calls != 1 {
		t.Fatal("unexpected retry")
	}
	_, err = f.Call(t.Context(), fakeCaller(func(_ context.Context, r request) (reply, error) {
		return reply{RequestID: r.RequestID, ID: r.ID, Payload: "true"}, nil
	}), 1)
	_ = stageError(t, err, "output")
}

// Use the real Python registry without sockets as a second, independent transport.
func pythonCaller(t *testing.T, root string, defs ...Definition) fakeCaller {
	t.Helper()
	manifest, err := makeManifest(root, defs)
	if err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err = os.WriteFile(path, config, 0600); err != nil {
		t.Fatal(err)
	}
	return func(ctx context.Context, r request) (reply, error) {
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, "python3", "-B", "-c", `import json,sys
from pyproc_worker.functions import load_registry
print(json.dumps(load_registry(sys.argv[1]).invoke(json.load(sys.stdin))))`, path)
		cmd.Stdin = strings.NewReader(string(data))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("registry %s %v", out, err)
		}
		var resp reply
		if err = json.Unmarshal(out, &resp); err != nil {
			t.Fatalf("registry failed %s %v", out, err)
		}
		return resp, nil
	}
}

func TestInterpreterAndUnix(t *testing.T) {
	root := project(t)
	price := mustNew[priceInput, int64](t, "pricing.calculate")
	wrong := mustNew[int64, int64](t, "pricing.wrong")
	crash := mustNew[int64, int64](t, "pricing.crash")
	slow := mustNew[int64, int64](t, "pricing.slow")
	defs := []Definition{price, wrong, crash, slow}
	check := func(t *testing.T, c Caller) {
		for _, pair := range []struct {
			in   priceInput
			want int64
		}{
			{priceInput{Price: 44}, 42}, {priceInput{42, Some(int64(0))}, 42}, {priceInput{42, Null[int64]()}, 42}, {priceInput{Price: 9007199254740995}, 9007199254740993},
		} {
			got, err := price.Call(t.Context(), c, pair.in)
			if err != nil || got != pair.want {
				t.Fatalf("price = %v, %v", got, err)
			}
		}
		_, err := wrong.Call(t.Context(), c, 1)
		e := stageError(t, err, "output")
		if e.Expected != "int64" || e.Actual != "bool" || !e.MayHaveExecuted() {
			t.Fatal(e)
		}
		_, err = crash.Call(t.Context(), c, 1)
		_ = stageError(t, err, "execution")
	}
	t.Run("Process", func(t *testing.T) { check(t, pythonCaller(t, root, defs...)) })
	t.Run("Unix", func(t *testing.T) {
		c, err := Open(t.Context(), Options{Root: root, Workers: 2}, defs...)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := c.Close(); err != nil {
				t.Error(err)
			}
		}()
		check(t, c)
		unregistered := mustNew[int64, string](t, "pricing.wrong")
		_, err = unregistered.Call(t.Context(), c, 1)
		_ = stageError(t, err, "contract")
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		_, err = slow.Call(ctx, c, 1)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("deadline: %v", err)
		}
		if err = c.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err = os.Stat(c.dir); !os.IsNotExist(err) {
			t.Fatal("workspace left behind")
		}
	})
}

func TestBootstrapRejectsOldWorkerAndBadSignature(t *testing.T) {
	root := project(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	worker := t.TempDir()
	if err := os.WriteFile(filepath.Join(worker, "pyproc_worker.py"), []byte("# legacy worker"), 0400); err != nil {
		t.Fatal(err)
	}
	f := mustNew[struct{}, int64](t, "pricing.calculate")
	for _, runtime := range []string{worker, t.TempDir(), ""} {
		_, err := Open(t.Context(), Options{Root: root, Runtime: runtime}, f)
		if runtime != "" && (err == nil || !strings.Contains(err.Error(), "matching pyproc-worker")) {
			t.Fatalf("wrong runtime accepted %v", err)
		}
		if err == nil || !strings.Contains(err.Error(), "registration") {
			t.Fatalf("wrong registration result %v", err)
		}
		if files, err := os.ReadDir(tmp); err != nil || len(files) != 0 {
			t.Fatalf("left temporary files %v %v", files, err)
		}
	}
}

func TestRejectsPreviousReplyForSameBinding(t *testing.T) {
	f := mustNew[int64, int64](t, "counts.echo")
	var previous reply
	c := fakeCaller(func(_ context.Context, r request) (reply, error) {
		if previous.ID == "" {
			data, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(data, &previous); err != nil {
				t.Fatal(err)
			}
		}
		return previous, nil
	})
	if n, err := f.Call(t.Context(), c, 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := f.Call(t.Context(), c, 2); !stageError(t, err, "contract").MayHaveExecuted() {
		t.Fatal("unsafe retry")
	}
}

func TestStartupRequiresLiveWorkers(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(startupStatus(ctx, 1, 1), context.Canceled) {
		t.Fatal("canceled startup accepted")
	}
	if startupStatus(t.Context(), 1, 2) == nil {
		t.Fatal("accepted dead worker")
	}
	if err := startupStatus(t.Context(), 2, 2); err != nil {
		t.Fatal(err)
	}
}
