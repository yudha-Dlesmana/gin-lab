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

func TestTheReconnectCeilingCannotSitBelowItsFloor(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("RABBITMQ_RECONNECT_BASE_DELAY", "10s")
	t.Setenv("RABBITMQ_RECONNECT_MAX_DELAY", "1s")

	if _, err := Load(version); err == nil {
		t.Fatal("Load() = nil with a ceiling below the floor: the backoff would be clamped down " +
			"to the ceiling on the first retry and hammer a broker that is already struggling")
	}
}
