//go:build externalbin

package mediabin

func (b *Binary[T]) resolve() (string, string, error) {
	path, err := ResolveExternal(b.Name, b.EnvVar)
	return path, "", err
}
