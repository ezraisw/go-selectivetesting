package aliased

import "testing"

func TestInferredAlias(t *testing.T) {
	v := Make()
	_ = v
}

func TestNoAlias(t *testing.T) {}
