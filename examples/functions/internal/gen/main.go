// Command gen regenerates the checked application functions.
package main

import (
	"bytes"
	"log"
	"os"

	counts "github.com/YuminosukeSato/pyproc/examples/functions"
	"github.com/YuminosukeSato/pyproc/pkg/functions"
)

func main() {
	write("count_gen.go", functions.Wrapper{Package: "counts", Name: "Count", Binding: "CountBinding", Input: "int64", Output: "int64"}, counts.CountBinding)
	write("price_gen.go", functions.Wrapper{Package: "counts", Name: "CalculatePrice", Binding: "PriceBinding", Input: "PriceInput", Output: "float64"}, counts.PriceBinding)
}

func write[I, O any](file string, w functions.Wrapper, f *functions.Function[I, O]) {
	var dst bytes.Buffer
	if err := functions.Generate(&dst, w, f); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(file, dst.Bytes(), 0644); err != nil {
		log.Fatal(err)
	}
}
