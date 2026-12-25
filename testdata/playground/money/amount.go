package money

type Amount struct{ Cents int }

func New(cents int) Amount { return Amount{Cents: cents} }

func (a Amount) Add(b Amount) Amount { return Amount{Cents: a.Cents + b.Cents} }
