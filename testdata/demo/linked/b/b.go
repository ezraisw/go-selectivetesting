package b

import (
	_ "unsafe"

	"example.com/demo/linked/a"
)

//go:linkname secret example.com/demo/linked/a.secret
func secret() int

//go:linkname hidden example.com/demo/linked/a.T.hidden
func hidden(a.T) int

//go:linkname pointer example.com/demo/linked/a.(*T).pointer
func pointer(*a.T) int

func Sum() int { return secret() + hidden(a.T{}) + pointer(&a.T{}) }
