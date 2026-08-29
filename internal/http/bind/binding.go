package bind

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/validation"

	ut "github.com/go-playground/universal-translator"
)

var trans ut.Translator

func Setup() error {
	engine, ok := binding.Validator.Engine().(*validator.Validate)
	if !ok {
		return errors.New("gin binding validator is not *validator.Validate")
	}

	t, err := validation.Configure(engine, "json")
	if err != nil {
		return err
	}
	if err := validation.RegisterDuration(engine, t); err != nil {
		return err
	}
	if err := validation.RegisterHTTPURL(engine, t); err != nil {
		return err
	}
	trans = t

	return nil
}

func FieldErrors(err error) []apperror.FieldError {
	var ve validator.ValidationErrors
	if !errors.As(err, &ve) {
		return nil
	}

	out := make([]apperror.FieldError, 0, len(ve))
	for _, fe := range ve {
		out = append(out, apperror.FieldError{
			Field:   fe.Field(),
			Message: message(fe),
		})
	}
	return out
}

func message(fe validator.FieldError) string {
	if trans == nil {
		return fe.Error()
	}
	return fe.Translate(trans)
}

func Error(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return apperror.PayloadTooLarge("request body too large", err)
	}

	if field := FieldErrors(err); len(field) > 0 {
		return apperror.ValidationFields("request validation failed", field)
	}

	return apperror.Wrap(apperror.CodeValidation, "malformed request body", err)
}
