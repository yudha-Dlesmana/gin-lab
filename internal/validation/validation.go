package validation

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/go-playground/locales/en"
	"github.com/go-playground/validator/v10"

	ut "github.com/go-playground/universal-translator"
	entrans "github.com/go-playground/validator/v10/translations/en"
)

func New(tagName string) (*validator.Validate, ut.Translator, error) {
	v := validator.New()
	trans, err := Configure(v, tagName)
	if err != nil {
		return nil, nil, err
	}
	if err := RegisterDuration(v, trans); err != nil {
		return nil, nil, err
	}
	if err := RegisterHTTPURL(v, trans); err != nil {
		return nil, nil, err
	}
	if err := RegisterFeatureFlag(v, trans, tagName); err != nil {
		return nil, nil, err
	}
	return v, trans, nil
}

func Configure(v *validator.Validate, tagName string) (ut.Translator, error) {
	v.RegisterTagNameFunc(func(field reflect.StructField) string {
		name, _, _ := strings.Cut(field.Tag.Get(tagName), ",")
		if name == "" || name == "-" {
			return field.Name
		}
		return name
	})

	locale := en.New()
	uni := ut.New(locale, locale)

	trans, found := uni.GetTranslator("en")
	if !found {
		return nil, errors.New("translator 'en' not found")
	}
	if err := entrans.RegisterDefaultTranslations(v, trans); err != nil {
		return nil, fmt.Errorf("register translations: %w", err)
	}

	return trans, nil
}

func RegisterMessage(v *validator.Validate, trans ut.Translator, tag, template string) error {
	register := func(t ut.Translator) error {
		return t.Add(tag, template, true)
	}
	translate := func(t ut.Translator, fe validator.FieldError) string {
		msg, err := t.T(fe.Tag(), fe.Field(), fe.Param())
		if err != nil {
			return fe.Error()
		}
		return msg
	}
	if err := v.RegisterTranslation(tag, trans, register, translate); err != nil {
		return fmt.Errorf("register %s translation: %w", tag, err)
	}
	return nil
}

var durationType = reflect.TypeFor[time.Duration]()

func durationRule(tag string, valid func(field, param time.Duration) bool) validator.Func {
	return func(fl validator.FieldLevel) bool {
		if fl.Field().Type() != durationType {
			panic(fmt.Sprintf("validation: %s on %s field %q, want time.Duration",
				tag, fl.Field().Type(), fl.FieldName()))
		}

		param, err := time.ParseDuration(fl.Param())
		if err != nil {
			panic(fmt.Sprintf("validation: %s=%q on field %q: %v",
				tag, fl.Param(), fl.FieldName(), err))
		}
		return valid(time.Duration(fl.Field().Int()), param)
	}
}

func RegisterDuration(v *validator.Validate, trans ut.Translator) error {
	bounds := []struct {
		tag      string
		template string
		valid    func(field, param time.Duration) bool
	}{
		{"gtedur", "{0} must be {1} or greater",
			func(field, param time.Duration) bool { return field >= param }},
		{"ltedur", "{0} must be {1} or less",
			func(field, param time.Duration) bool { return field <= param }},
	}
	for _, b := range bounds {
		if err := v.RegisterValidation(b.tag, durationRule(b.tag, b.valid)); err != nil {
			return fmt.Errorf("register %s: %w", b.tag, err)
		}
		if err := RegisterMessage(v, trans, b.tag, b.template); err != nil {
			return err
		}
	}
	return nil
}

func RegisterHTTPURL(v *validator.Validate, trans ut.Translator) error {
	return RegisterMessage(v, trans, "http_url", "{0} must be a URL with http or https scheme")
}

func empty(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Slice, reflect.Map:
		return v.Len() == 0
	default:
		return v.IsZero()
	}
}

func flagIsOn(tagName string) validator.Func {
	return func(fl validator.FieldLevel) bool {
		parent := fl.Parent()
		for parent.Kind() == reflect.Pointer {
			parent = parent.Elem()
		}

		typ := parent.Type()
		for i := range typ.NumField() {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get(tagName), ",")
			if name == fl.Param() && parent.Field(i).Kind() == reflect.Bool {
				return parent.Field(i).Bool()
			}
		}

		panic(fmt.Sprintf("validation: %s=%q on field %q: no bool field carries that %s tag",
			fl.GetTag(), fl.Param(), fl.FieldName(), tagName))
	}
}

func RegisterFeatureFlag(v *validator.Validate, trans ut.Translator, tagName string) error {
	on := flagIsOn(tagName)

	rules := []struct {
		tag      string
		template string
		valid    validator.Func
	}{
		{"requiredifon", "{0} is required while {1} is true",
			func(fl validator.FieldLevel) bool { return !on(fl) || !empty(fl.Field()) }},
		{"excludedunlesson", "{0} must stay unset while {1} is false",
			func(fl validator.FieldLevel) bool { return on(fl) || empty(fl.Field()) }},
	}
	for _, r := range rules {
		if err := v.RegisterValidation(r.tag, r.valid); err != nil {
			return fmt.Errorf("register %s: %w", r.tag, err)
		}
		if err := RegisterMessage(v, trans, r.tag, r.template); err != nil {
			return err
		}
	}

	return nil
}
