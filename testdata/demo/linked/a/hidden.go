package a

func (T) hidden() int { return 1 }

func (*T) pointer() int { return 1 }
