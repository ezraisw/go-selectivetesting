package store

import (
	"testing"

	"example.com/shop/money"
)

func TestSave(t *testing.T) {
	m := NewMemory()
	want := Order{ID: "a", Total: money.New(100)}
	if err := m.Save(want); err != nil {
		t.Fatal(err)
	}
	if got, ok := m.Find("a"); !ok || got != want {
		t.Errorf("Find(a) = %v, %v, want %v", got, ok, want)
	}
}

func TestSeeded(t *testing.T) {
	if got, ok := NewMemory().Find("seed-2"); !ok || got.Total != money.New(2000) {
		t.Errorf("Find(seed-2) = %v, %v, want 2000 cents", got, ok)
	}
}

func TestExtra(t *testing.T) {
	if got, ok := NewMemory().Find("extra-1"); !ok || got.Total != money.New(300) {
		t.Errorf("Find(extra-1) = %v, %v, want 300 cents", got, ok)
	}
}
