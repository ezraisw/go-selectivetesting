package iface

type Doer interface{ Do() int }

type impl struct{}

func New() Doer { return impl{} }
