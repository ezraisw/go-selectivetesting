package hidden

import "testing"

func TestType(t *testing.T) { _ = T{} }

func TestIface(t *testing.T) { call(T{}) }

func TestNone(t *testing.T) {}
