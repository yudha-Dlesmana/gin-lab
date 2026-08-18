package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

const secretValue = "not-a-real-secret"
const version = "dev"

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

func clearConfigEnv(t *testing.T) {
	t.Helper()

	keys := tagged(t, reflect.TypeOf(Config{}))
	if len(keys) == 0 {
		t.Fatal("no mapstructure keys found on Config: nothing would be cleared and every default assertion below would read the ambient environment")
	}

	for _, key := range keys {
		old, ok := os.LookupEnv(key)
		if !ok {
			continue
		}
		t.Setenv(key, old)

		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unset %s: %v", key, err)
		}
	}
}

func setRequiredEnv(t *testing.T) {
	t.Helper()

	clearConfigEnv(t)

	t.Setenv("POSTGRES_USER", "app")
	t.Setenv("POSTGRES_PASSWORD", secretValue)
	t.Setenv("MINIO_ACCESS_KEY", "access")
	t.Setenv("MINIO_SECRET_KEY", secretValue)
}

func TestLoadAppliesHTTPDefaults(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load(version)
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
		{"HandlerTimeout", cfg.Http.HandlerTimeout, 18 * time.Second},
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

	cfg, err := Load(version)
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

func TestLoadRejectsInvalidHTTPTimeouts(t *testing.T) {
	tests := map[string]struct {
		key   string
		value string
	}{
		"write timeout below read timeout":       {"HTTP_WRITE_TIMEOUT", "5s"},
		"read header timeout above read timeout": {"HTTP_READ_HEADER_TIMEOUT", "20s"},
		"timeout below one second":               {"HTTP_IDLE_TIMEOUT", "500ms"},
		"max header bytes too small":             {"HTTP_MAX_HEADER_BYTES", "1024"},
		"handler timeout above write timeout":    {"HTTP_HANDLER_TIMEOUT", "25s"},

		"handler timeout equal to write timeout": {"HTTP_HANDLER_TIMEOUT", "20s"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv(tt.key, tt.value)

			if _, err := Load(version); err == nil {
				t.Errorf("Load() = nil, want error for %s=%s", tt.key, tt.value)
			}
		})
	}
}

func TestLoadAppliesTracingDefaults(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Tracing.Enabled {
		t.Error("tracing defaults to on, so a service with no collector spends its shutdown budget flushing to nothing")
	}
	if want := "http://localhost:4318"; cfg.Tracing.Endpoint != want {
		t.Errorf("Endpoint = %q, want %q", cfg.Tracing.Endpoint, want)
	}
	if cfg.Tracing.SampleRatio != 1 {
		t.Errorf("SampleRatio = %v, want 1", cfg.Tracing.SampleRatio)
	}
}

func TestLoadReadsTracingFromEnv(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("TRACING_ENABLED", "true")
	t.Setenv("TRACING_ENDPOINT", "http://tempo:4318")
	t.Setenv("TRACING_SAMPLE_RATIO", "0.25")

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if !cfg.Tracing.Enabled {
		t.Error("Enabled = false, want true")
	}
	if want := "http://tempo:4318"; cfg.Tracing.Endpoint != want {
		t.Errorf("Endpoint = %q, want %q", cfg.Tracing.Endpoint, want)
	}
	if cfg.Tracing.SampleRatio != 0.25 {
		t.Errorf("SampleRatio = %v, want 0.25", cfg.Tracing.SampleRatio)
	}
}

func TestLoadRejectsSchemelessTracingEndpoint(t *testing.T) {
	for _, endpoint := range []string{"tempo:4318", "127.0.0.1:4318", "localhost:4318", "not a url"} {
		t.Run(endpoint, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("TRACING_ENABLED", "true")
			t.Setenv("TRACING_ENDPOINT", endpoint)

			if _, err := Load(version); err == nil {
				t.Errorf("Load() = nil, want an error for TRACING_ENDPOINT=%q", endpoint)
			}
		})
	}
}

func TestLoadRejectsABrokenEndpointEvenWhileTracingIsOff(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("TRACING_ENABLED", "false")
	t.Setenv("TRACING_ENDPOINT", "tempo:4318")

	if _, err := Load(version); err == nil {
		t.Error("Load() = nil, want an error: a bad endpoint should fail before it is switched on")
	}
}

func TestLoadRejectsSampleRatioOutOfRange(t *testing.T) {
	for _, ratio := range []string{"-0.1", "1.1", "2"} {
		t.Run(ratio, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("TRACING_SAMPLE_RATIO", ratio)

			if _, err := Load(version); err == nil {
				t.Errorf("Load() = nil, want an error for TRACING_SAMPLE_RATIO=%s", ratio)
			}
		})
	}
}

func TestLoadLeavesTheProfilersOff(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Profiling.BlockProfileRate != 0 {
		t.Errorf("BlockProfileRate = %d, want 0: the block profiler costs something for as long "+
			"as it runs, so no service pays for it without asking",
			cfg.Profiling.BlockProfileRate)
	}
	if cfg.Profiling.MutexProfileFraction != 0 {
		t.Errorf("MutexProfileFraction = %d, want 0", cfg.Profiling.MutexProfileFraction)
	}
}

func TestLoadReadsProfilingFromEnv(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("PPROF_BLOCK_PROFILE_RATE", "10000")
	t.Setenv("PPROF_MUTEX_PROFILE_FRACTION", "100")

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Profiling.BlockProfileRate != 10000 {
		t.Errorf("BlockProfileRate = %d, want 10000", cfg.Profiling.BlockProfileRate)
	}
	if cfg.Profiling.MutexProfileFraction != 100 {
		t.Errorf("MutexProfileFraction = %d, want 100", cfg.Profiling.MutexProfileFraction)
	}
}

func TestLoadRejectsNegativeProfilingRates(t *testing.T) {
	for _, key := range []string{"PPROF_BLOCK_PROFILE_RATE", "PPROF_MUTEX_PROFILE_FRACTION"} {
		t.Run(key, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv(key, "-1")

			if _, err := Load(version); err == nil {
				t.Errorf("Load() = nil, want an error for %s=-1: a negative value does not mean "+
					"off — runtime.SetMutexProfileFraction reads the rate in force and changes "+
					"nothing, so the setting would silently do the opposite of what it says", key)
			}
		})
	}
}

func TestLoadAcceptsTrustedProxyRanges(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("TRUSTED_PROXIES", "10.0.0.0/8 192.168.0.0/16")

	cfg, err := Load("test")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := []string{"10.0.0.0/8", "192.168.0.0/16"}
	if len(cfg.Http.TrustedProxies) != len(want) {
		t.Fatalf("TrustedProxies = %v, want %v: the value is split on whitespace, not on commas",
			cfg.Http.TrustedProxies, want)
	}
	for i, entry := range want {
		if cfg.Http.TrustedProxies[i] != entry {
			t.Errorf("TrustedProxies[%d] = %q, want %q", i, cfg.Http.TrustedProxies[i], entry)
		}
	}
}

func TestLoadLeavesTrustedProxiesEmpty(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load("test")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(cfg.Http.TrustedProxies) != 0 {
		t.Errorf("TrustedProxies = %v, want empty: a default here would trust something nobody "+
			"asked to trust", cfg.Http.TrustedProxies)
	}
}

func TestLoadRejectsAMalformedTrustedProxy(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("TRUSTED_PROXIES", "10.0.0.0/8 not-a-cidr")

	if _, err := Load("test"); err == nil {
		t.Error("a malformed range was accepted: gin keeps the entries it managed to parse, so " +
			"the pod would trust half of what the ConfigMap says and report nothing")
	}
}

func TestLoadRejectsABareAddressWithoutAMask(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("TRUSTED_PROXIES", "10.0.0.9")

	if _, err := Load("test"); err == nil {
		t.Error("a bare address was accepted: gin would widen it to /32 on its own, but then the " +
			"file no longer says what is trusted, and two spellings of one thing drift apart")
	}
}

func TestLoadRejectsTrustingEveryAddress(t *testing.T) {
	for _, everything := range []string{"0.0.0.0/0", "::/0", "10.0.0.0/8 0.0.0.0/0"} {
		t.Run(everything, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("TRUSTED_PROXIES", everything)

			if _, err := Load("test"); err == nil {
				t.Errorf("%q was accepted: it trusts X-Forwarded-For from anyone, which is the "+
					"same as having no rate limit and no client address at all. Gin warns about "+
					"this only from engine.Run, which this service never calls", everything)
			}
		})
	}
}

func TestLoadRejectsAnOutboundBudgetThatOutlastsTheHandler(t *testing.T) {
	tests := map[string]struct {
		key   string
		value string
	}{
		"per-attempt timeout raised":     {"OUTBOUND_TIMEOUT", "6s"},
		"budget exactly at the handler":  {"OUTBOUND_TIMEOUT", "5900ms"},
		"one attempt too many":           {"OUTBOUND_MAX_ATTEMPTS", "4"},
		"backoff alone eats the headway": {"OUTBOUND_RETRY_BASE_DELAY", "2s"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv(tt.key, tt.value)

			_, err := Load(version)
			if err == nil {
				t.Fatalf("Load() = nil for %s=%s: the retry budget outlives HTTP_HANDLER_TIMEOUT, so "+
					"the caller gets a bare 504 while the real downstream error never reaches the "+
					"response", tt.key, tt.value)
			}
			if !strings.Contains(err.Error(), "HTTP_HANDLER_TIMEOUT") {
				t.Errorf("error = %q, want it to name the key the operator has to move", err)
			}
		})
	}
}

func TestLoadAcceptsTheShippedOutboundBudget(t *testing.T) {
	setRequiredEnv(t)

	if _, err := Load(version); err != nil {
		t.Fatalf("Load() error = %v: the defaults in this file must fit inside HTTP_HANDLER_TIMEOUT, "+
			"or every fresh clone fails to boot", err)
	}
}
