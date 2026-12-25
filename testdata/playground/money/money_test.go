package money

import "testing"

func TestAdd(t *testing.T) {
	if got := New(100).Add(New(50)); got != New(150) {
		t.Errorf("sum = %v, want 150 cents", got)
	}
}

func TestMaxCents(t *testing.T) {
	if MaxCents != 100_000 {
		t.Errorf("MaxCents = %d, want 100000", MaxCents)
	}
}

func TestPriceAlias(t *testing.T) {
	if (Price{Cents: 1}) != New(1) {
		t.Error("Price is not Amount")
	}
}
