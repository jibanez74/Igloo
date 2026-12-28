package helpers

import (
	"database/sql"
	"testing"
)

// A zero value stores as NULL; NullFloat64FromPtr's zero case delegates to
// NullFloat64 and is pinned there.
func TestNullConstructors(t *testing.T) {
	value := 2.5
	tests := []struct {
		name string
		got  any
		want any
	}{
		{"NullString/empty", NullString(""), sql.NullString{}},
		{"NullString/value", NullString("value"), sql.NullString{String: "value", Valid: true}},
		{"NullInt64/zero", NullInt64(0), sql.NullInt64{}},
		{"NullInt64/value", NullInt64(42), sql.NullInt64{Int64: 42, Valid: true}},
		{"NullFloat64/zero", NullFloat64(0), sql.NullFloat64{}},
		{"NullFloat64/value", NullFloat64(1.25), sql.NullFloat64{Float64: 1.25, Valid: true}},
		{"NullFloat64FromPtr/nil", NullFloat64FromPtr(nil), sql.NullFloat64{}},
		{"NullFloat64FromPtr/value", NullFloat64FromPtr(&value), sql.NullFloat64{Float64: value, Valid: true}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("got %#v, want %#v", tt.got, tt.want)
			}
		})
	}
}

func TestStringPtrFromNull(t *testing.T) {
	invalid := StringPtrFromNull(sql.NullString{})
	if invalid != nil {
		t.Fatalf("StringPtrFromNull(invalid) = %v, want nil", invalid)
	}

	got := StringPtrFromNull(sql.NullString{String: "value", Valid: true})
	if got == nil || *got != "value" {
		t.Fatalf("StringPtrFromNull(valid) = %v, want pointer to value", got)
	}
}

func TestFloat64PtrFromNull(t *testing.T) {
	invalid := Float64PtrFromNull(sql.NullFloat64{})
	if invalid != nil {
		t.Fatalf("Float64PtrFromNull(invalid) = %v, want nil", invalid)
	}

	got := Float64PtrFromNull(sql.NullFloat64{Float64: 3.5, Valid: true})
	if got == nil || *got != 3.5 {
		t.Fatalf("Float64PtrFromNull(valid) = %v, want pointer to value", got)
	}
}

func TestInt64PtrFromNull(t *testing.T) {
	invalid := Int64PtrFromNull(sql.NullInt64{})
	if invalid != nil {
		t.Fatalf("Int64PtrFromNull(invalid) = %v, want nil", invalid)
	}

	got := Int64PtrFromNull(sql.NullInt64{Int64: 0, Valid: true})
	if got == nil || *got != 0 {
		t.Fatalf("Int64PtrFromNull(valid) = %v, want pointer to 0", got)
	}
}
