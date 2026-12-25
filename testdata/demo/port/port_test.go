package port

import "testing"

// An in-package test makes the loader type-check this package twice, which gives two distinct Store types.
func TestRequest(t *testing.T) { _ = Request{} }
