package counts

import "github.com/YuminosukeSato/pyproc/pkg/functions"

// PriceInput leaves an omitted discount to the application's own default.
type PriceInput struct {
	Price    float64                     `py:"price,pos"`
	Discount functions.Optional[float64] `py:"discount,optional"`
}

// PriceBinding is the source for the generated CalculatePrice wrapper.
var PriceBinding = bindPrice()

func bindPrice() *functions.Function[PriceInput, float64] {
	f, err := functions.New[PriceInput, float64]("shop.pricing.calculate")
	if err != nil {
		panic(err)
	}
	return f
}
