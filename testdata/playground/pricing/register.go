package pricing

import "example.com/shop/money"

func init() { Register("half", half) }

func init() { Register("free", free) }

func half(amount money.Amount) money.Amount { return money.New(amount.Cents / 2) }

func free(money.Amount) money.Amount { return money.New(0) }
