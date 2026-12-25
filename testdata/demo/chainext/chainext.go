package chainext

import "example.com/demo/chain"

func UseLeaf() int { return chain.Leaf() }

func Unrelated() int { return 3 }
