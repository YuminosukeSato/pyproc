package functions

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestGenerateAndStaleBinding(t *testing.T) {
	f, err := Adapt("counts.echo", countAdapter())
	if err != nil {
		t.Fatal(err)
	}
	options := Wrapper{Package: "counts", Name: "Count", Binding: "countBinding", Input: "int64", Output: "int64"}
	var a, b bytes.Buffer
	for _, dst := range []*bytes.Buffer{&a, &b} {
		if err := Generate(dst, options, f); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) || !strings.Contains(a.String(), f.ID()) {
		t.Fatal("unstable or unpinned binding")
	}
	for _, name := range []string{"", "_", "for", "x; panic()", "injected.Thing", "init"} {
		options.Name = name
		if err := Generate(&a, options, f); err == nil {
			t.Fatalf("unsafe name %q", name)
		}
	}
	called := 0
	c := fakeCaller(func(_ context.Context, r request) (reply, error) {
		called++
		return reply{ID: r.ID, RequestID: r.RequestID, Payload: r.Payload}, nil
	})
	changed := countAdapter()
	changed.Version = "2"
	v2, err := Adapt("counts.echo", changed)
	if err != nil {
		t.Fatal(err)
	}
	_, err = CallChecked(t.Context(), c, v2, f.ID(), int64(42))
	if stageError(t, err, "contract").MayHaveExecuted() || called != 0 {
		t.Fatal("stale wrapper ran")
	}
	got, err := CallChecked(t.Context(), c, f, f.ID(), int64(42))
	if err != nil || got != 42 || called != 1 {
		t.Fatal("checked call diverged")
	}
	type before struct {
		Count int64 `py:"count"`
	}
	type after struct {
		Count int64 `py:"total"`
	}
	old := mustNew[before, int64](t, "counts.sum")
	current := mustNew[after, int64](t, "counts.sum")
	_, err = CallChecked(t.Context(), c, current, old.ID(), after{})
	_ = stageError(t, err, "contract")
	if called != 1 {
		t.Fatal("changed argument dispatched")
	}
}

func TestApplicationLayout(t *testing.T) {
	type child struct{ Amount int64 }
	type order struct {
		Rows []child
		Next *order
	}
	layout := applicationLayout(reflect.TypeFor[order]())
	if !strings.Contains(layout, "Amount") || !strings.Contains(layout, "int64") || len(layout) > 1000 {
		t.Fatalf("missed nested app layout %s", layout)
	}
}

func TestWrapperDeclarationsCannotShadowBinding(t *testing.T) {
	f := mustNew[int64, int64](t, "counts.echo")
	for _, binding := range []string{"input", "ctx", "caller", "context", "functions"} {
		var dst bytes.Buffer
		w := Wrapper{Package: "counts", Name: "Count", Input: "int64", Output: "int64", Binding: binding}
		if err := Generate(&dst, w, f); err == nil || dst.Len() != 0 {
			t.Errorf("generated shadowed binding %s", binding)
		}
	}
}
