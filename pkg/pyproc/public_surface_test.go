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
	fileSet := token.NewFileSet()
	var exportedDecls []string
	for _, fileName := range pkg.GoFiles {
		parsedFile, err := parser.ParseFile(fileSet, fileName, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.FileExports(parsedFile)
		for _, decl := range parsedFile.Decls {
			if funcDecl, ok := decl.(*ast.FuncDecl); ok {
				funcDecl.Body = nil
			}
			var formattedDecl bytes.Buffer
			if err := format.Node(&formattedDecl, fileSet, decl); err != nil {
				t.Fatal(err)
			}
			exportedDecls = append(exportedDecls, formattedDecl.String())
		}
	}
	sort.Strings(exportedDecls)
	currentAPI := strings.Join(exportedDecls, "\n\n") + "\n"
	const snapshotPath = "testdata/public-api.txt"
	if *updateSurface {
		if err := os.WriteFile(snapshotPath, []byte(currentAPI), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	approvedAPI, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	if currentAPI != string(approvedAPI) {
		t.Fatal("public declarations changed: inspect with go test ./pkg/pyproc -run '^TestPublicSurface$' -args -update-public-surface and git diff -- pkg/pyproc/testdata/public-api.txt")
	}
}
