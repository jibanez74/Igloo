//go:build !externalbin

package mediabin

func (b *Binary[T]) resolve() (string, string, error) {
	b.cacheLock = lockCacheEntry(b.Name, b.Embedded)
	return extractEmbeddedZstd(b.Name, b.Embedded)
}
