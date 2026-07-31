package validation

import (
	"errors"
	"strings"
	"testing"

	"github.com/go-playground/validator/v10"
)

func firstFieldError(t *testing.T, v *validator.Validate, s any) validator.FieldError {
	t.Helper()

	err := v.Struct(s)
	if err == nil {
		t.Fatal("v.Struct() error = nil, want validation error")
	}

	var ve validator.ValidationErrors
	if !errors.As(err, &ve) {
		t.Fatalf("v.Struct() error = %T, want validator.ValidationErrors", err)
	}
	if len(ve) != 1 {
		t.Fatalf("len(ve) = %d, want 1", len(ve))
	}
	return ve[0]
}

func TestNewResolvesFieldNameFromTag(t *testing.T) {
	tests := []struct {
		name    string
		tagName string
		input   any
		want    string
	}{
		{
			name:    "reads the configured tag",
			tagName: "json",
			input: struct {
				Email string `json:"email" validate:"required"`
			}{},
			want: "email",
		},
		{
			name:    "reads a non-json tag",
			tagName: "mapstructure",
			input: struct {
				DBHost string `mapstructure:"db_host" validate:"required"`
			}{},
			want: "db_host",
		},
		{
			name:    "strips tag options after the comma",
			tagName: "json",
			input: struct {
				Email string `json:"email,omitempty" validate:"required"`
			}{},
			want: "email",
		},
		{
			name:    "falls back to the Go name when the tag is absent",
			tagName: "json",
			input: struct {
				Email string `validate:"required"`
			}{},
			want: "Email",
		},
		{
			name:    "falls back to the Go name when the tag is a dash",
			tagName: "json",
			input: struct {
				Email string `json:"-" validate:"required"`
			}{},
			want: "Email",
		},
		{
			name:    "falls back to the Go name when the tag name does not match",
			tagName: "mapstructure",
			input: struct {
				Email string `json:"email" validate:"required"`
			}{},
			want: "Email",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, _, err := New(tt.tagName)
			if err != nil {
				t.Fatalf("New(%q) error = %v", tt.tagName, err)
			}

			if got := firstFieldError(t, v, tt.input).Field(); got != tt.want {
				t.Errorf("Field() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNewTranslatesMessage(t *testing.T) {
	v, trans, err := New("json")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	req := struct {
		Email string `json:"email" validate:"required,email"`
	}{Email: "not-an-email"}

	msg := firstFieldError(t, v, req).Translate(trans)

	if strings.Contains(msg, "Key:") {
		t.Errorf("message is untranslated validator text: %q", msg)
	}
	if !strings.Contains(msg, "email") {
		t.Errorf("message = %q, want it to name the email field", msg)
	}
}

func TestNewReturnsConfiguredValidator(t *testing.T) {
	v, trans, err := New("json")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if v == nil {
		t.Error("validator is nil")
	}
	if trans == nil {
		t.Error("translator is nil")
	}
}
