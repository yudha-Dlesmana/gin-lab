package bind_test

import (
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"

	. "gin-boilerplate/internal/http/bind"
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

func TestSetupOptsIntoTheRulesRequestsCanSpell(t *testing.T) {
	if err := Setup(); err != nil {
		t.Fatalf("Setup() error = %v", err)
	}

	req := struct {
		Endpoint string        `json:"endpoint" binding:"http_url"`
		Every    time.Duration `json:"every" binding:"gtedur=1s"`
	}{Endpoint: "tempo:4318", Every: time.Millisecond}

	engine, _ := binding.Validator.Engine().(*validator.Validate)
	fields := FieldErrors(engine.Struct(req))

	if len(fields) != 2 {
		t.Fatalf("len(fields) = %d, want 2: Setup no longer registers the rules a DTO may spell, so "+
			"validator panics or stays silent on tags the request layer accepts", len(fields))
	}
	for _, f := range fields {
		if strings.Contains(f.Message, "Key:") {
			t.Errorf("%s: message is untranslated validator text: %q. Configure carries no message "+
				"for these tags, so Setup has to ask for them by name", f.Field, f.Message)
		}
	}
}
