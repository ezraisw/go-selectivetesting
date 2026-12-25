package pricing

import (
	"testing"

	"example.com/shop/money"
)

func TestHalf(t *testing.T) {
	if got, err := Apply("half", money.New(100)); err != nil || got != money.New(50) {
		t.Errorf("half of 100 cents = %v, %v, want 50 cents", got, err)
	}
}

func TestNone(t *testing.T) {
	if got, err := Apply("none", money.New(100)); err != nil || got != money.New(100) {
		t.Errorf("no discount on 100 cents = %v, %v, want 100 cents", got, err)
	}
}

func TestUnknown(t *testing.T) {
	if _, err := Apply("unknown", money.New(100)); err == nil {
		t.Error("an unknown discount was applied without an error")
	}
}
