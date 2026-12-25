package order

import (
	"testing"

	"example.com/shop/money"
	"example.com/shop/store"
)

type mockStore struct{ saved []store.Order }

func (m *mockStore) Save(order store.Order) error {
	m.saved = append(m.saved, order)
	return nil
}

func (m *mockStore) Find(string) (store.Order, bool) { return store.Order{}, false }

// Never touches the real store.
func TestPlaceWithMock(t *testing.T) {
	mock := &mockStore{}
	if err := New(mock).Place("a", money.New(100), "half"); err != nil {
		t.Fatal(err)
	}
	if len(mock.saved) != 1 || mock.saved[0].Total != money.New(50) {
		t.Errorf("saved %v, want one order over 50 cents", mock.saved)
	}
}
