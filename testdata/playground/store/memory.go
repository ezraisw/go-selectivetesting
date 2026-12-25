package store

import (
	"errors"

	"example.com/shop/cache"
)

// Memory is the OrderStore that the shop really uses.
type Memory struct{ orders *cache.Cache[string, Order] }

// NewMemory returns a store that already holds the embedded orders.
func NewMemory() *Memory {
	m := &Memory{orders: cache.New[string, Order]()}
	for _, order := range append(parseOrders(seedOrders), parseOrders(extraOrders)...) {
		m.orders.Set(order.ID, order)
	}
	return m
}

func (m *Memory) Save(order Order) error {
	if order.ID == "" {
		return errors.New("order has no ID")
	}
	m.orders.Set(order.ID, order)
	return nil
}

func (m *Memory) Find(id string) (Order, bool) { return m.orders.Get(id) }
