package pricing

import (
	"fmt"

	"example.com/shop/money"
)

type Discount func(money.Amount) money.Amount

var discounts = map[string]Discount{}

func Register(name string, discount Discount) { discounts[name] = discount }

// Apply applies the discount that was registered under name.
func Apply(name string, amount money.Amount) (money.Amount, error) {
	discount, ok := discounts[name]
	if !ok {
		return money.Amount{}, fmt.Errorf("unknown discount %q", name)
	}
	return discount(amount), nil
}
