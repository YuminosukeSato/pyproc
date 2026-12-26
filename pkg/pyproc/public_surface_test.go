package pyproc_test

import (
	"bytes"
	"flag"
	"go/ast"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
)

var updateSurface = flag.Bool("update-public-surface", false, "record reviewed pyproc declarations")

// TestPublicSurface catches unreviewed API changes, including configuration tags.
// This is a syntactic snapshot of the default build. The wire tests cover behavior.
func TestPublicSurface(t *testing.T) {
	pkg, err := build.Default.ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	files := token.NewFileSet()
	var surface []string
	for _, name := range pkg.GoFiles {
		f, err := parser.ParseFile(files, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.FileExports(f)
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok {
				fn.Body = nil
			}
			var buf bytes.Buffer
			if err := format.Node(&buf, files, decl); err != nil {
				t.Fatal(err)
			}
			surface = append(surface, buf.String())
		}
	}
	sort.Strings(surface)
	actual := strings.Join(surface, "\n\n") + "\n"
	const path = "testdata/public-api.txt"
	if *updateSurface {
		if err := os.WriteFile(path, []byte(actual), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if actual != string(want) {
		t.Fatal("public declarations changed: inspect with go test ./pkg/pyproc -run '^TestPublicSurface$' -args -update-public-surface and git diff -- pkg/pyproc/testdata/public-api.txt")
	}
}
