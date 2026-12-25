package cache

type Cache[K comparable, V any] struct{ values map[K]V }

func New[K comparable, V any]() *Cache[K, V] {
	return &Cache[K, V]{values: make(map[K]V)}
}
