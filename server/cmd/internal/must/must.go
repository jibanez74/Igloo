// Package must holds one-line test assertions that stop the test on failure.
package must

import (
	"net/http/httptest"
	"testing"
)

// NoErr stops the test when err is not nil, prefixed by label when given.
func NoErr(t testing.TB, err error, label ...string) {
	t.Helper()
	switch {
	case err == nil:
	case len(label) == 0:
		t.Fatal(err)
	default:
		t.Fatalf("%s: %v", label[0], err)
	}
}

// Eq stops the test when got != want.
func Eq[T comparable](t testing.TB, label string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

// Status stops the test unless rec answered code, printing the body.
func Status(t testing.TB, rec *httptest.ResponseRecorder, code int) {
	t.Helper()
	if rec.Code != code {
		t.Fatalf("status = %d, want %d: %s", rec.Code, code, rec.Body.String())
	}
}
