package store

import _ "embed"

// An embedded file below testdata/, so two rules apply to it.
//
//go:embed testdata/extra.sql
var extraOrders string
