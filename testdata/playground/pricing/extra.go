package pricing

import "example.com/shop/money"

func init() { Register("none", none) }

func none(amount money.Amount) money.Amount { return amount }
