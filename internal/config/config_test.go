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
	"time"
)

const secretValue = "not-a-real-secret"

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

// setRequiredEnv fills the fields that have no default, so Load reaches the
// HTTP section instead of failing on Postgres/MinIO credentials.
func setRequiredEnv(t *testing.T) {
	t.Helper()

	t.Setenv("POSTGRES_USER", "app")
	t.Setenv("POSTGRES_PASSWORD", secretValue)
	t.Setenv("MINIO_ACCESS_KEY", "access")
	t.Setenv("MINIO_SECRET_KEY", secretValue)
}

// The HTTP defaults must be durations, not raw numbers: viper reads an int
// default as nanoseconds, which would make every timeout ~15ns.
func TestLoadAppliesHTTPDefaults(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	durations := []struct {
		name string
		got  time.Duration
		want time.Duration
	}{
		{"ReadHeaderTimeout", cfg.Http.ReadHeaderTimeout, 5 * time.Second},
		{"ReadTimeout", cfg.Http.ReadTimeout, 15 * time.Second},
		{"WriteTimeout", cfg.Http.WriteTimeout, 20 * time.Second},
		{"IdleTimeout", cfg.Http.IdleTimeout, 60 * time.Second},
	}
	for _, d := range durations {
		if d.got != d.want {
			t.Errorf("%s = %v, want %v", d.name, d.got, d.want)
		}
	}

	if cfg.Http.MaxHeaderBytes != 1<<20 {
		t.Errorf("MaxHeaderBytes = %d, want %d", cfg.Http.MaxHeaderBytes, 1<<20)
	}
}

func TestLoadReadsHTTPTimeoutsFromEnv(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("HTTP_READ_TIMEOUT", "30s")
	t.Setenv("HTTP_WRITE_TIMEOUT", "45s")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Http.ReadTimeout != 30*time.Second {
		t.Errorf("ReadTimeout = %v, want 30s", cfg.Http.ReadTimeout)
	}
	if cfg.Http.WriteTimeout != 45*time.Second {
		t.Errorf("WriteTimeout = %v, want 45s", cfg.Http.WriteTimeout)
	}
}

// WriteTimeout starts counting once the headers are read, so it also covers
// reading the body. A value below ReadTimeout kills slow but valid uploads.
func TestLoadRejectsInvalidHTTPTimeouts(t *testing.T) {
	tests := map[string]struct {
		key   string
		value string
	}{
		"write timeout below read timeout":       {"HTTP_WRITE_TIMEOUT", "5s"},
		"read header timeout above read timeout": {"HTTP_READ_HEADER_TIMEOUT", "20s"},
		"timeout below one second":               {"HTTP_IDLE_TIMEOUT", "500ms"},
		"max header bytes too small":             {"HTTP_MAX_HEADER_BYTES", "1024"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv(tt.key, tt.value)

			if _, err := Load(); err == nil {
				t.Errorf("Load() = nil, want error for %s=%s", tt.key, tt.value)
			}
		})
	}
}
