//go:build amd64

package asm

import "testing"

func TestEntry(t *testing.T) {
	if got := Entry(); got != 1 {
		t.Errorf("Entry() = %d, want 1", got)
	}
}
