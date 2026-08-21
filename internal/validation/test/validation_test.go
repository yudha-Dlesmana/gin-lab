package validation_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-playground/validator/v10"

	. "gin-boilerplate/internal/validation"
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

func TestDurationRulesCompare(t *testing.T) {
	type atLeast struct {
		D time.Duration `json:"timeout" validate:"gtedur=1s"`
	}
	type atMost struct {
		D time.Duration `json:"timeout" validate:"ltedur=1s"`
	}

	tests := []struct {
		name  string
		input any
		valid bool
	}{
		{"gtedur accepts a larger value", atLeast{D: 2 * time.Second}, true},
		{"gtedur accepts the boundary", atLeast{D: time.Second}, true},
		{"gtedur rejects a smaller value", atLeast{D: 500 * time.Millisecond}, false},
		{"ltedur accepts a smaller value", atMost{D: 500 * time.Millisecond}, true},
		{"ltedur accepts the boundary", atMost{D: time.Second}, true},
		{"ltedur rejects a larger value", atMost{D: 2 * time.Second}, false},
	}

	v, _, err := New("json")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := v.Struct(tt.input) == nil; got != tt.valid {
				t.Errorf("v.Struct(%+v) valid = %t, want %t", tt.input, got, tt.valid)
			}
		})
	}
}

func TestDurationRulesTranslateMessage(t *testing.T) {
	v, trans, err := New("json")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	req := struct {
		D time.Duration `json:"timeout" validate:"gtedur=1s"`
	}{D: time.Millisecond}

	msg := firstFieldError(t, v, req).Translate(trans)

	if strings.Contains(msg, "Key:") {
		t.Errorf("message is untranslated validator text: %q", msg)
	}
	for _, want := range []string{"timeout", "1s"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message = %q, want it to contain %q", msg, want)
		}
	}
}

func TestDurationRulesPanicOnMisuse(t *testing.T) {
	tests := map[string]any{
		"field is not a duration": struct {
			N int `json:"n" validate:"gtedur=1s"`
		}{N: 5},
		"parameter is not a duration": struct {
			D time.Duration `json:"timeout" validate:"gtedur=nope"`
		}{D: time.Second},
	}

	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			v, _, err := New("json")
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}

			defer func() {
				if recover() == nil {
					t.Error("v.Struct() did not panic, want a panic on a misused tag")
				}
			}()
			_ = v.Struct(input)
		})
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

func TestHTTPURLRejectsEverythingWithoutAnHTTPScheme(t *testing.T) {
	v, _, err := New("mapstructure")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	tests := map[string]bool{
		"http://tempo:4318":  true,
		"https://tempo:4318": true,
		"tempo:4318":         false,
		"127.0.0.1:4318":     false,
		"ftp://tempo:4318":   false,
		"http://":            false,
		"not a url":          false,
	}

	for endpoint, valid := range tests {
		t.Run(endpoint, func(t *testing.T) {
			req := struct {
				E string `mapstructure:"TRACING_ENDPOINT" validate:"http_url"`
			}{E: endpoint}

			if got := v.Struct(req) == nil; got != valid {
				t.Errorf("v.Struct(%q) valid = %t, want %t", endpoint, got, valid)
			}
		})
	}
}

func TestHTTPURLTranslatesMessage(t *testing.T) {
	v, trans, err := New("mapstructure")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	req := struct {
		E string `mapstructure:"TRACING_ENDPOINT" validate:"http_url"`
	}{E: "tempo:4318"}

	msg := firstFieldError(t, v, req).Translate(trans)

	if strings.Contains(msg, "Key:") {
		t.Errorf("message is untranslated validator text: %q", msg)
	}
	if !strings.Contains(msg, "TRACING_ENDPOINT") {
		t.Errorf("message = %q, want it to name the field", msg)
	}
	for _, want := range []string{"http", "https"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message = %q, want it to say which schemes are accepted (%q missing)", msg, want)
		}
	}
}

func TestConfigureDoesNotRegisterTheOptionalRules(t *testing.T) {
	v := validator.New()
	if _, err := Configure(v, "json"); err != nil {
		t.Fatalf("Configure() error = %v", err)
	}

	defer func() {
		r := recover()
		if r == nil {
			t.Error("v.Struct() did not panic: Configure registered gtedur by itself, which puts a " +
				"config-only rule into every validator that calls it, including the one gin uses " +
				"for request binding. Keep the optional rules opt-in")
			return
		}
		if msg, ok := r.(string); !ok || !strings.Contains(msg, "gtedur") {
			t.Errorf("recover() = %v, want a panic naming the undefined gtedur tag", r)
		}
	}()

	_ = v.Struct(struct {
		D time.Duration `json:"timeout" validate:"gtedur=1s"`
	}{D: time.Millisecond})
}

func TestConfigureLeavesHTTPURLWithoutAMessage(t *testing.T) {
	v := validator.New()
	trans, err := Configure(v, "mapstructure")
	if err != nil {
		t.Fatalf("Configure() error = %v", err)
	}

	req := struct {
		E string `mapstructure:"TRACING_ENDPOINT" validate:"http_url"`
	}{E: "tempo:4318"}

	msg := firstFieldError(t, v, req).Translate(trans)

	if !strings.Contains(msg, "Key:") {
		t.Errorf("message = %q, want the raw validator text. http_url is a rule baked into "+
			"validator but carries no default English translation, so RegisterHTTPURL is the only "+
			"thing standing between a caller and a message no user can read", msg)
	}
}
