package gift

import "example.com/shop/money"

// Price returns the price of a gift in cents.
func Price() int { return money.New(500).Cents }
