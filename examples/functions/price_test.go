package counts

import (
	"encoding/json"
	"os/exec"
	"testing"

	"github.com/YuminosukeSato/pyproc/pkg/functions"
)

func TestUnixPrice(t *testing.T) {
	checkPrice(t, functions.Options{Root: "testdata", Python: "python3"})
}

func checkPrice(t *testing.T, opts functions.Options) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), opts.Python, "-B", "-c", `import json
from shop.pricing import calculate
print(json.dumps([calculate(1000.0), calculate(1000.0, discount=0.0), calculate(1000.0, discount=0.2)]))`)
	cmd.Dir = opts.Root
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Python comparison: %s %v", data, err)
	}
	var baseline []float64
	if json.Unmarshal(data, &baseline) != nil || len(baseline) != 3 {
		t.Fatal("invalid baseline")
	}
	c := open(t, opts, PriceBinding)
	for i, tc := range []struct {
		discount functions.Optional[float64]
		want     float64
	}{
		{want: 900}, {functions.Some(0.0), 1000}, {functions.Some(0.2), 800},
	} {
		in := PriceInput{Price: 1000, Discount: tc.discount}
		direct, err := PriceBinding.Call(t.Context(), c, in)
		if err != nil {
			t.Fatal(err)
		}
		generated, err := CalculatePrice(t.Context(), c, in)
		if err != nil || generated != tc.want || direct != tc.want || baseline[i] != tc.want {
			t.Fatalf("case %d: python %v, direct %v, generated %v, expected %v, error %v", i, baseline[i], direct, generated, tc.want, err)
		}
	}
}
