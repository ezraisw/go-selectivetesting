package order

import (
	"errors"

	"example.com/shop/money"
	"example.com/shop/pricing"
	"example.com/shop/store"
)

type Service struct{ orders store.OrderStore }

func New(orders store.OrderStore) *Service { return &Service{orders: orders} }

// Place saves an order after applying a discount to its total.
func (s *Service) Place(id string, total money.Amount, discount string) error {
	if total.Cents > money.MaxCents {
		return errors.New("total is too high")
	}
	discounted, err := pricing.Apply(discount, total)
	if err != nil {
		return err
	}
	return s.orders.Save(store.Order{ID: id, Total: discounted})
}
