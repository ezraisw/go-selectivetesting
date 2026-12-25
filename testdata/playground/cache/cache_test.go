package cache

import "testing"

func TestGet(t *testing.T) {
	c := New[string, int]()
	c.Set("a", 1)
	if got, ok := c.Get("a"); !ok || got != 1 {
		t.Errorf("Get(a) = %d, %v, want 1, true", got, ok)
	}
}

func TestEmpty(t *testing.T) {
	if New[string, int]() == nil {
		t.Error("New returned nil")
	}
}
