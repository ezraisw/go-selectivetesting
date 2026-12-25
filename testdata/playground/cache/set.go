package cache

func (c *Cache[K, V]) Set(key K, value V) { c.values[key] = value }
