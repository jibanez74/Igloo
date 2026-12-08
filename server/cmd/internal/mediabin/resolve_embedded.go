//go:build !externalbin

package mediabin

func (b *Binary[T]) resolve() (string, string, error) {
	return extractEmbeddedZstd(b.Name, b.Embedded)
}
