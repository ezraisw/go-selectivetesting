package shop_test

import (
	"fmt"
	"testing"

	"example.com/shop"
	"example.com/shopplugins/gift"
)

func currentVersion() string { return shop.Version() }

func TestVersion(t *testing.T) {
	if got := currentVersion(); got != "1.0" {
		t.Errorf("version = %q, want 1.0", got)
	}
}

func ExampleVersion() {
	fmt.Println(shop.Version())
	// Output: 1.0
}

func FuzzParseSKU(f *testing.F) {
	f.Add("mug-12")
	f.Add("mug")
	f.Fuzz(func(t *testing.T, sku string) {
		if name, _, err := shop.ParseSKU(sku); err == nil && name == "" {
			t.Errorf("ParseSKU(%q) returned an empty name without an error", sku)
		}
	})
}

// The only link to money is through the plugin, which is in another module.
func TestGiftPlugin(t *testing.T) {
	if got := gift.Price(); got != 500 {
		t.Errorf("Price() = %d, want 500", got)
	}
}
