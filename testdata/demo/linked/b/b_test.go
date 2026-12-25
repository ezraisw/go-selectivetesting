package b

import "testing"

func TestSum(t *testing.T) {
	if got := Sum(); got != 3 {
		t.Errorf("Sum() = %d, want 3", got)
	}
}
