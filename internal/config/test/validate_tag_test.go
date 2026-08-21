package config_test

import (
	"reflect"
	"strings"
	"testing"

	. "gin-boilerplate/internal/config"
)

// siblingRules name another field of the same struct in their parameter. Every
// one of them is a silent no-op when that name does not resolve: the validator
// skips the rule instead of reporting it, so a field that was renamed or deleted
// leaves a tag behind that reads like a constraint and enforces nothing.
var siblingRules = map[string]bool{
	"required_if": true, "required_unless": true, "required_with": true,
	"required_without": true, "excluded_if": true, "excluded_unless": true,
	"eqfield": true, "nefield": true,
	"gtfield": true, "gtefield": true, "ltfield": true, "ltefield": true,
}

func TestEveryValidateRuleNamesAFieldThatExists(t *testing.T) {
	for _, section := range reflect.VisibleFields(reflect.TypeFor[Config]()) {
		if section.Type.Kind() != reflect.Struct {
			continue
		}
		checkSection(t, section.Type)
	}
}

func checkSection(t *testing.T, sec reflect.Type) {
	t.Helper()

	for i := range sec.NumField() {
		field := sec.Field(i)
		for _, rule := range strings.Split(field.Tag.Get("validate"), ",") {
			name, param, ok := strings.Cut(rule, "=")
			if !ok || !siblingRules[name] {
				continue
			}

			// required_if takes "Field value"; the *field rules take "Field".
			target, _, _ := strings.Cut(param, " ")
			if _, found := sec.FieldByName(target); found {
				continue
			}

			t.Errorf("%s.%s has %s=%s, but %s has no field %q: the rule is skipped in silence, "+
				"so the constraint reads as enforced and is not",
				sec.Name(), field.Name, name, param, sec.Name(), target)
		}
	}
}
