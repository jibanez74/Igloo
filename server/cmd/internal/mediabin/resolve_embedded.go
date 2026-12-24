//go:build !externalbin

package mediabin

import "path/filepath"

func (b *Binary[T]) resolve() (string, string, error) {
	path, extractedDir, err := extractEmbeddedZstd(b.Name, b.Embedded)
	cached := err == nil && extractedDir == ""
	if cached {
		b.cacheLock = lockCacheEntry(filepath.Dir(path))
	}
	return path, extractedDir, err
}
