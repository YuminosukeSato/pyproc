// Command gen regenerates the checked count function.
package main

import (
	"bytes"
	"log"
	"os"

	counts "github.com/YuminosukeSato/pyproc/examples/functions"
	"github.com/YuminosukeSato/pyproc/pkg/functions"
)

func main() {
	var dst bytes.Buffer
	w := functions.Wrapper{Package: "counts", Name: "Count", Binding: "CountBinding", Input: "int64", Output: "int64"}
	if err := functions.Generate(&dst, w, counts.CountBinding); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("count_gen.go", dst.Bytes(), 0644); err != nil {
		log.Fatal(err)
	}
}
