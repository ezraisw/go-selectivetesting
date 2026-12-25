package hidden

// Nothing calls plain, and no interface has a method of that name, so nothing can.
func (T) plain() int { return 1 }
