package mocked

import (
	"testing"

	"example.com/demo/port"
)

type mockStore struct{}

func (mockStore) Save(port.Request) error { return nil }

// Never touches the real store in portimpl.
func TestMocked(t *testing.T) { _ = Handle(mockStore{}) }
