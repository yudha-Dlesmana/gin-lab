package validation

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/go-playground/locales/en"
	ut "github.com/go-playground/universal-translator"
	"github.com/go-playground/validator/v10"
	entrans "github.com/go-playground/validator/v10/translations/en"
)

func New(tagName string) (*validator.Validate, ut.Translator, error) {
	v := validator.New()
	trans, err := configure(v, tagName)
	if err != nil {
		return nil, nil, err
	}
	return v, trans, nil
}

func configure(v *validator.Validate, tagName string) (ut.Translator, error) {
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
