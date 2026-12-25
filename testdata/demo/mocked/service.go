package mocked

import "example.com/demo/port"

func Handle(s port.Store) error { return s.Save(port.Request{}) }
