package validation

import (
	"strings"
	"testing"

	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
)

func TestFieldErrorsUsesJSONNameAndPlainMessage(t *testing.T) {
	if err := Setup(); err != nil {
		t.Fatalf("Setup() error = %v", err)
	}

	req := struct {
		Email string `json:"email" binding:"required,email"`
	}{Email: "not-an-email"}

	engine, _ := binding.Validator.Engine().(*validator.Validate)
	fields := FieldErrors(engine.Struct(req))

	if len(fields) != 1 {
		t.Fatalf("len(fields) = %d, want 1", len(fields))
	}
	if fields[0].Field != "email" {
		t.Errorf("Field = %q, want %q", fields[0].Field, "email")
	}
	if strings.Contains(fields[0].Message, "Key:") {
		t.Errorf("Message is untranslated validator text: %q", fields[0].Message)
	}
}
