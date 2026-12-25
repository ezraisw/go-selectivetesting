package demo_test

import (
	"testing"

	"example.com/demo"
)

func callRoot() int { return demo.Root() }

func TestThroughHelper(t *testing.T) { callRoot() }

func TestNothing(t *testing.T) {}
