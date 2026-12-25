package shipping

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	Setup()
	os.Exit(m.Run())
}

func TestCost(t *testing.T) {
	if got := Cost(2); got != 400 {
		t.Errorf("Cost(2) = %d, want 400", got)
	}
}

func TestFree(t *testing.T) {
	if got := Cost(0); got != 0 {
		t.Errorf("Cost(0) = %d, want 0", got)
	}
}
