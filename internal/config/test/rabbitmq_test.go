package config_test

import (
	"strings"
	"testing"

	. "gin-boilerplate/internal/config"
)

// brokerDetails is the whole shape an operator fills in to switch the broker on.
// No RABBITMQ_* key carries a default: the values live in .env.example and in the
// ConfigMap, where a reader can see them, rather than in a fallback inside Load.
var brokerDetails = map[string]string{
	"RABBITMQ_HOST":                 "rabbitmq",
	"RABBITMQ_PORT":                 "5672",
	"RABBITMQ_USER":                 "app",
	"RABBITMQ_PASSWORD":             secretValue,
	"RABBITMQ_VHOST":                "/",
	"RABBITMQ_EXCHANGE":             "events",
	"RABBITMQ_QUEUE":                "gin-boilerplate",
	"RABBITMQ_PREFETCH":             "20",
	"RABBITMQ_PUBLISH_TIMEOUT":      "5s",
	"RABBITMQ_MAX_ATTEMPTS":         "3",
	"RABBITMQ_RETRY_DELAY":          "15s",
	"RABBITMQ_RECONNECT_BASE_DELAY": "1s",
	"RABBITMQ_RECONNECT_MAX_DELAY":  "30s",
}

func TestAServiceWithoutABrokerStillBoots(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v: no RABBITMQ_* key may be demanded while the broker is off, or the "+
			"broker becomes mandatory for everyone", err)
	}

	if cfg.RabbitMQ.Enabled {
		t.Error("RABBITMQ_ENABLED defaults to true: a fresh clone would refuse to start until " +
			"someone runs a broker")
	}
}

func TestEnablingRabbitMQDemandsItsConnectionDetails(t *testing.T) {
	for missing := range brokerDetails {
		t.Run(missing, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("RABBITMQ_ENABLED", "true")

			for key, value := range brokerDetails {
				if key == missing {
					continue
				}
				t.Setenv(key, value)
			}

			_, err := Load(version)
			if err == nil {
				t.Fatalf("Load() = nil with %s unset: the pod starts, dials a broker it cannot "+
					"address, and the failure surfaces at the first publish instead of at boot", missing)
			}
			if !strings.Contains(err.Error(), missing) {
				t.Errorf("error = %q, want it to name %s", err, missing)
			}
		})
	}
}

func TestAllTheConnectionDetailsTogetherAreEnough(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("RABBITMQ_ENABLED", "true")

	for key, value := range brokerDetails {
		t.Setenv(key, value)
	}

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v: this is the shape .env.example ships, so it has to be accepted "+
			"exactly as written", err)
	}

	if !cfg.RabbitMQ.Enabled {
		t.Error("Enabled = false after RABBITMQ_ENABLED=true")
	}
}

func TestRetrySettingsStayInsideTheirBounds(t *testing.T) {
	cases := map[string]struct {
		key, value string
		why        string
	}{
		"zero attempts": {"RABBITMQ_MAX_ATTEMPTS", "0",
			"attempts count the first delivery too, so one already means no retry and zero means nothing"},
		"attempts above ceiling": {"RABBITMQ_MAX_ATTEMPTS", "11",
			"a typo would keep a poisoned message circling long before anyone sees it in the DLQ"},
		"delay below floor": {"RABBITMQ_RETRY_DELAY", "99ms",
			"expiration is sent in whole milliseconds, and the floor is what keeps it clear of " +
				"\"0\", which fires the retry with no pause at all"},
		"delay above ceiling": {"RABBITMQ_RETRY_DELAY", "16m",
			"the broker closes the channel on an expiration it considers too large, and that " +
				"channel is the one every ordinary publish shares"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("RABBITMQ_ENABLED", "true")
			for key, value := range brokerDetails {
				t.Setenv(key, value)
			}
			t.Setenv(tc.key, tc.value)

			_, err := Load(version)
			if err == nil {
				t.Fatalf("Load() = nil with %s=%s: %s", tc.key, tc.value, tc.why)
			}
			if !strings.Contains(err.Error(), tc.key) {
				t.Errorf("error = %q, want it to name %s", err, tc.key)
			}
		})
	}
}

func TestRetrySettingsAcceptTheirEdges(t *testing.T) {
	for _, edge := range []map[string]string{
		{"RABBITMQ_MAX_ATTEMPTS": "1", "RABBITMQ_RETRY_DELAY": "100ms"},
		{"RABBITMQ_MAX_ATTEMPTS": "10", "RABBITMQ_RETRY_DELAY": "15m"},
	} {
		t.Run(edge["RABBITMQ_MAX_ATTEMPTS"]+"x"+edge["RABBITMQ_RETRY_DELAY"], func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("RABBITMQ_ENABLED", "true")
			for key, value := range brokerDetails {
				t.Setenv(key, value)
			}
			for key, value := range edge {
				t.Setenv(key, value)
			}

			cfg, err := Load(version)
			if err != nil {
				t.Fatalf("Load: %v: the bound itself must be a legal value", err)
			}
			if got := cfg.RabbitMQ.MaxAttempts; got < 1 {
				t.Errorf("MaxAttempts = %d, want the value from RABBITMQ_MAX_ATTEMPTS", got)
			}
			if cfg.RabbitMQ.RetryDelay <= 0 {
				t.Errorf("RetryDelay = %v, want the value from RABBITMQ_RETRY_DELAY", cfg.RabbitMQ.RetryDelay)
			}
		})
	}
}

func TestTheReconnectCeilingCannotSitBelowItsFloor(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("RABBITMQ_RECONNECT_BASE_DELAY", "10s")
	t.Setenv("RABBITMQ_RECONNECT_MAX_DELAY", "1s")

	if _, err := Load(version); err == nil {
		t.Fatal("Load() = nil with a ceiling below the floor: the backoff would be clamped down " +
			"to the ceiling on the first retry and hammer a broker that is already struggling")
	}
}
