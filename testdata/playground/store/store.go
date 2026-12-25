package store

import "example.com/shop/money"

type Order struct {
	ID    string
	Total money.Amount
}

type OrderStore interface {
	Save(order Order) error
	Find(id string) (Order, bool)
}
