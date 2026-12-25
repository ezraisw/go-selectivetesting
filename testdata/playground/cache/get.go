package cache

func (c *Cache[K, V]) Get(key K) (V, bool) {
	value, ok := c.values[key]
	return value, ok
}
