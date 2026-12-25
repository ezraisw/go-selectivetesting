package store

import (
	_ "embed"
	"fmt"
	"strings"

	"example.com/shop/money"
)

//go:embed seed.sql
var seedOrders string

// parseOrders reads the values of INSERT statements such as "INSERT INTO orders VALUES ('a', 100);".
func parseOrders(sql string) []Order {
	var orders []Order
	for _, line := range strings.Split(sql, "\n") {
		var (
			id    string
			cents int
		)
		line = strings.NewReplacer("'", " ", ",", " ").Replace(line)
		if _, err := fmt.Sscanf(line, "INSERT INTO orders VALUES ( %s %d);", &id, &cents); err != nil {
			continue
		}
		orders = append(orders, Order{ID: id, Total: money.New(cents)})
	}
	return orders
}
