package shop

import (
	"fmt"
	"strconv"
	"strings"
)

// ParseSKU splits a SKU such as "mug-12" into its name and number.
func ParseSKU(sku string) (string, int, error) {
	name, number, ok := strings.Cut(sku, "-")
	if !ok || name == "" {
		return "", 0, fmt.Errorf("invalid SKU %q", sku)
	}
	n, err := strconv.Atoi(number)
	if err != nil {
		return "", 0, fmt.Errorf("invalid SKU %q: %w", sku, err)
	}
	return name, n, nil
}
