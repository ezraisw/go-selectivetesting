package portimpl

import "example.com/demo/port"

// Save is promoted to Store through embedding.
func (*base) Save(port.Request) error { return nil }
