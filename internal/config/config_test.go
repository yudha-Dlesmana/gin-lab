package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"
)

const secretValue = "d57d682a6cb716d40af123e665ab2c4c0845bda71598d03b3ae1536041ad8f27"

func TestSecretRedactedByFmt(t *testing.T) {
	s := Secret(secretValue)

	for _, verb := range []string{"%v", "%s", "%q", "%+v", "%#v"} {
		if got := fmt.Sprintf(verb, s); strings.Contains(got, secretValue) {
			t.Errorf("%s leaked the secret: %s", verb, got)
		}
	}
}

func TestSecretRedactedInsideStruct(t *testing.T) {
	cfg := PostgresConfig{User: "app", Password: Secret(secretValue)}

	for _, verb := range []string{"%v", "%+v", "%#v"} {
		if got := fmt.Sprintf(verb, cfg); strings.Contains(got, secretValue) {
			t.Errorf("%s leaked the secret through the struct: %s", verb, got)
		}
	}
}

func TestSecretRedactedInJSON(t *testing.T) {
	encoded, err := json.Marshal(PostgresConfig{User: "app", Password: Secret(secretValue)})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	if bytes.Contains(encoded, []byte(secretValue)) {
		t.Errorf("json leaked the secret: %s", encoded)
	}
	if !bytes.Contains(encoded, []byte("[REDACTED]")) {
		t.Errorf("json did not redact the secret: %s", encoded)
	}
}

func TestSecretRedactedInLogs(t *testing.T) {
	cfg := PostgresConfig{User: "app", Password: Secret(secretValue)}

	handlers := map[string]func(io.Writer) slog.Handler{
		"text": func(w io.Writer) slog.Handler { return slog.NewTextHandler(w, nil) },
		"json": func(w io.Writer) slog.Handler { return slog.NewJSONHandler(w, nil) },
	}

	for name, newHandler := range handlers {
		var buf bytes.Buffer

		slog.New(newHandler(&buf)).Info("config", slog.Any("postgres", cfg))

		if strings.Contains(buf.String(), secretValue) {
			t.Errorf("%s handler leaked the secret: %s", name, buf.String())
		}
	}
}

func TestSecretRevealReturnsRawValue(t *testing.T) {
	if got := Secret(secretValue).Reveal(); got != secretValue {
		t.Errorf("Reveal() = %q, want %q", got, secretValue)
	}
}

func TestDSNEscapesSpecialCharacters(t *testing.T) {
	const password = `p@ss:w/rd?#x`

	cfg := PostgresConfig{
		Host:     "localhost",
		Port:     "5432",
		Name:     "boilerplate",
		User:     "app",
		Password: Secret(password),
		SSLMode:  "disable",
	}

	dsn := cfg.DSN()

	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("DSN is not a valid URL: %v (%s)", err, dsn)
	}

	got, set := parsed.User.Password()
	if !set || got != password {
		t.Errorf("password round trip = %q, want %q", got, password)
	}
	if parsed.User.Username() != "app" {
		t.Errorf("user = %q, want %q", parsed.User.Username(), "app")
	}
	if parsed.Host != "localhost:5432" {
		t.Errorf("host = %q, want %q", parsed.Host, "localhost:5432")
	}
	if parsed.Path != "/boilerplate" {
		t.Errorf("path = %q, want %q", parsed.Path, "/boilerplate")
	}
	if mode := parsed.Query().Get("sslmode"); mode != "disable" {
		t.Errorf("sslmode = %q, want %q", mode, "disable")
	}
}
