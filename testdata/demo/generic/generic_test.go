package generic

import "testing"

func TestGet(t *testing.T) { NewBox(1).Get() }

func TestNew(t *testing.T) { NewBox("a") }
