package service_test

import (
	"testing"

	"example.com/demo/portimpl"
	"example.com/demo/service"
)

func TestHandle(t *testing.T) { _ = service.Handle(&portimpl.Store{}) }

func TestPing(t *testing.T) { service.Ping() }
