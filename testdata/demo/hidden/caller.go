package hidden

type caller interface{ viaIface() int }

func call(c caller) int { return c.viaIface() }
