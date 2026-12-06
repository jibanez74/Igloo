package must

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"
)

// recorder captures what a failing assertion reports instead of stopping the
// real test.
type recorder struct {
	testing.TB
	failed  bool
	message string
}

func (r *recorder) Helper() {}

func (r *recorder) Fatal(args ...any) {
	r.failed = true
	r.message = fmt.Sprint(args...)
}

func (r *recorder) Fatalf(format string, args ...any) {
	r.failed = true
	r.message = fmt.Sprintf(format, args...)
}

func TestNoErr(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		label   []string
		message string
	}{
		{name: "nil passes", err: nil},
		{name: "bare error", err: errors.New("boom"), message: "boom"},
		{name: "labeled error", err: errors.New("boom"), label: []string{"open db"}, message: "open db: boom"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &recorder{}
			NoErr(r, tc.err, tc.label...)
			if r.failed != (tc.message != "") || r.message != tc.message {
				t.Fatalf("NoErr reported failed=%v %q, want %q", r.failed, r.message, tc.message)
			}
		})
	}
}

func TestEq(t *testing.T) {
	r := &recorder{}
	Eq(r, "count", 3, 3)
	if r.failed {
		t.Fatalf("Eq failed on equal values: %q", r.message)
	}
	Eq(r, "count", 2, 3)
	if !r.failed || r.message != "count = 2, want 3" {
		t.Fatalf("Eq reported failed=%v %q", r.failed, r.message)
	}
}

func TestStatus(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.WriteHeader(404)
	rec.WriteString("missing")
	r := &recorder{}
	Status(r, rec, 404)
	if r.failed {
		t.Fatalf("Status failed on a match: %q", r.message)
	}
	Status(r, rec, 200)
	if !r.failed || r.message != "status = 404, want 200: missing" {
		t.Fatalf("Status reported failed=%v %q", r.failed, r.message)
	}
	r = &recorder{}
	Status(r, rec, 200, "lookup")
	if !r.failed || r.message != "lookup status = 404, want 200: missing" {
		t.Fatalf("labeled Status reported failed=%v %q", r.failed, r.message)
	}
}
