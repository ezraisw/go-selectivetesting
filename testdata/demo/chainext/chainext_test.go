package chainext_test

import (
	"testing"

	"example.com/demo/chainext"
)

func TestUseLeaf(t *testing.T) { chainext.UseLeaf() }

func TestUnrelated(t *testing.T) { chainext.Unrelated() }
