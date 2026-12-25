package generic

type Box[T any] struct{ v T }

func NewBox[T any](v T) Box[T] { return Box[T]{v: v} }
