package port

type Request struct{}

type Store interface{ Save(Request) error }
