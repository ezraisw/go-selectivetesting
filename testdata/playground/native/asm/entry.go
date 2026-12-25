//go:build amd64

package asm

// Entry is implemented in entry_amd64.s and calls value.
func Entry() int
