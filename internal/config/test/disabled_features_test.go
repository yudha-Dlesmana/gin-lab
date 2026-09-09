package config_test

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	. "gin-boilerplate/internal/config"
)

// featureDetails is every key a group owns, with a value an operator might
// plausibly leave behind after switching the group off.
var featureDetails = map[string]map[string]string{
	"AUTH_ENABLED": {
		"AUTH_JWKS_URL":   "http://localhost:4999/.well-known/jwks.json",
		"AUTH_ISSUER":     "http://localhost:4999/",
		"AUTH_AUDIENCE":   "boilerplate",
		"AUTH_ALGORITHMS": "RS256 ES256",
	},
	"RATELIMIT_ENABLED": {
		"RATELIMIT_RPS":   "100",
		"RATELIMIT_BURST": "50",
	},
	"REDIS_ENABLED":    redisWithSecrets(),
	"RABBITMQ_ENABLED": brokerDetails,
	"MINIO_ENABLED": {
		"MINIO_ENDPOINT":   "minio:9000",
		"MINIO_ACCESS_KEY": "access",
		"MINIO_SECRET_KEY": secretValue,
		"MINIO_BUCKET":     "invoices",
		"MINIO_USE_SSL":    "true",
	},
}

// redisWithSecrets adds the two keys redisDetails leaves out: REDIS_PASSWORD carries
// no required_if because an empty password is legitimate, and REDIS_DB carries none
// because 0 is a real database number that required_if would read as unset. Both are
// still values nobody chose while Redis is off.
func redisWithSecrets() map[string]string {
	details := maps.Clone(redisDetails)
	details["REDIS_PASSWORD"] = secretValue
	details["REDIS_DB"] = "5"

	return details
}

func TestAValueLeftBehindByADisabledFeatureIsRejected(t *testing.T) {
	for flag, details := range featureDetails {
		for key, value := range details {
			t.Run(key, func(t *testing.T) {
				setRequiredEnv(t)
				t.Setenv(key, value)

				_, err := Load(version)
				if err == nil {
					t.Fatalf("Load() = nil with %s=%s and %s off: the value is read by nothing "+
						"and contradicts the flag next to it, so the file stops describing what "+
						"the service does", key, value, flag)
				}
				if !strings.Contains(err.Error(), key) {
					t.Errorf("error = %q, want it to name %s", err, key)
				}
				if !strings.Contains(err.Error(), flag) {
					t.Errorf("error = %q, want it to name %s: the operator has to be told which "+
						"switch to flip, not only which line to delete", err, flag)
				}
			})
		}
	}
}

// loadWithDotEnv writes a .env file and loads through it. A blank line in that file
// is not the same input as a blank environment variable: viper drops an empty env var
// unless AllowEmptyEnv is set, so t.Setenv(key, "") reaches the config as unset, while
// "KEY=" in the file reaches it as an empty value — "" for a string, []string{} for a
// slice. Only the file exercises the second one.
func loadWithDotEnv(t *testing.T, body string) error {
	t.Helper()

	setRequiredEnv(t)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(body), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	t.Chdir(dir)

	_, err := Load(version)

	return err
}

func TestADisabledFeatureAcceptsItsKeysLeftBlank(t *testing.T) {
	var body strings.Builder
	for _, details := range featureDetails {
		for key := range details {
			body.WriteString(key)
			body.WriteString("=\n")
		}
	}

	if err := loadWithDotEnv(t, body.String()); err != nil {
		t.Fatalf("Load: %v: blanking a value is how an operator switches a group off without "+
			"losing the line that documents the key, so it has to keep working", err)
	}
}

// An empty AUTH_ALGORITHMS line and a missing one reach the config as two different
// values: []string{} and []string(nil). excluded_unless separates them by nil and would
// reject the blank line, so the rule lives in configInvariants, which counts entries and
// reads both as unset.
func TestABlankAuthAlgorithmsLineReadsAsUnset(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		if err := loadWithDotEnv(t, ""); err != nil {
			t.Fatalf("Load: %v", err)
		}
	})
	t.Run("blank", func(t *testing.T) {
		if err := loadWithDotEnv(t, "AUTH_ALGORITHMS=\n"); err != nil {
			t.Fatalf("Load: %v: the line is empty, so the message would tell an operator that "+
				"something they can see is unset must stay unset", err)
		}
	})
}

func TestEnablingAuthDemandsAnAlgorithmEvenAsABlankLine(t *testing.T) {
	err := loadWithDotEnv(t, "AUTH_ENABLED=true\n"+
		"AUTH_JWKS_URL=http://localhost:4999/.well-known/jwks.json\n"+
		"AUTH_ISSUER=http://localhost:4999/\n"+
		"AUTH_AUDIENCE=boilerplate\n"+
		"AUTH_ALGORITHMS=\n")
	if err == nil {
		t.Fatal("Load() = nil with a blank AUTH_ALGORITHMS and auth on: the verifier would run " +
			"with no permitted algorithm, which required_if cannot catch because []string{} is " +
			"not nil and counts as present")
	}
	if !strings.Contains(err.Error(), "AUTH_ALGORITHMS") {
		t.Errorf("error = %q, want it to name AUTH_ALGORITHMS", err)
	}
}

// requiredifon and excludedunlesson take the env-var name of their group's switch as
// their parameter and resolve it at boot by scanning the parent struct's mapstructure
// tags. A parameter that names nothing panics inside Load, which reports one field and
// stops; this checks every field at once and says which tag is wrong.
func TestEveryFeatureFlagRuleNamesASwitchInItsOwnStruct(t *testing.T) {
	featureRules := map[string]bool{"requiredifon": true, "excludedunlesson": true}

	for _, section := range reflect.VisibleFields(reflect.TypeFor[Config]()) {
		if section.Type.Kind() != reflect.Struct {
			continue
		}
		checkFeatureFlagParams(t, section.Type, featureRules)
	}
}

func checkFeatureFlagParams(t *testing.T, sec reflect.Type, featureRules map[string]bool) {
	t.Helper()

	for i := range sec.NumField() {
		field := sec.Field(i)
		for _, rule := range strings.Split(field.Tag.Get("validate"), ",") {
			name, param, ok := strings.Cut(rule, "=")
			if !ok || !featureRules[name] {
				continue
			}
			if switchField(sec, param) {
				continue
			}

			t.Errorf("%s.%s has %s=%s, but no bool field in %s carries the mapstructure tag %q: "+
				"the rule cannot find the flag it gates on, so Load panics instead of reporting "+
				"a config error", sec.Name(), field.Name, name, param, sec.Name(), param)
		}
	}
}

func switchField(sec reflect.Type, key string) bool {
	for i := range sec.NumField() {
		name, _, _ := strings.Cut(sec.Field(i).Tag.Get("mapstructure"), ",")
		if name == key && sec.Field(i).Type.Kind() == reflect.Bool {
			return true
		}
	}

	return false
}
