package config_test

import (
	"strings"
	"testing"
	"time"

	. "gin-boilerplate/internal/config"
)

func TestAServiceWithoutABrokerStillBoots(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.RabbitMQ.Enabled {
		t.Error("RABBITMQ_ENABLED defaults to true: a fresh clone would refuse to start until " +
			"someone runs a broker")
	}
}

func TestLoadAppliesRabbitMQDefaults(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v: every RABBITMQ_* key that is required unconditionally needs a "+
			"default, or the broker becomes mandatory for everyone", err)
	}

	if cfg.RabbitMQ.Port != "5672" {
		t.Errorf("Port = %q, want %q", cfg.RabbitMQ.Port, "5672")
	}
	if cfg.RabbitMQ.Vhost != "/" {
		t.Errorf("Vhost = %q, want %q", cfg.RabbitMQ.Vhost, "/")
	}
	if cfg.RabbitMQ.Prefetch != 20 {
		t.Errorf("Prefetch = %d, want 20", cfg.RabbitMQ.Prefetch)
	}

	durations := []struct {
		name string
		got  time.Duration
		want time.Duration
	}{
		{"PublishTimeout", cfg.RabbitMQ.PublishTimeout, 5 * time.Second},
		{"ReconnectBaseDelay", cfg.RabbitMQ.ReconnectBaseDelay, time.Second},
		{"ReconnectMaxDelay", cfg.RabbitMQ.ReconnectMaxDelay, 30 * time.Second},
	}
	for _, d := range durations {
		if d.got != d.want {
			t.Errorf("%s = %v, want %v", d.name, d.got, d.want)
		}
	}
}

func TestEnablingRabbitMQDemandsItsConnectionDetails(t *testing.T) {
	filled := map[string]string{
		"RABBITMQ_HOST":     "rabbitmq",
		"RABBITMQ_USER":     "app",
		"RABBITMQ_PASSWORD": secretValue,
		"RABBITMQ_EXCHANGE": "events",
		"RABBITMQ_QUEUE":    "gin-boilerplate",
	}

	for missing := range filled {
		t.Run(missing, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("RABBITMQ_ENABLED", "true")

			for key, value := range filled {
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
	t.Setenv("RABBITMQ_HOST", "rabbitmq")
	t.Setenv("RABBITMQ_USER", "app")
	t.Setenv("RABBITMQ_PASSWORD", secretValue)
	t.Setenv("RABBITMQ_EXCHANGE", "events")
	t.Setenv("RABBITMQ_QUEUE", "gin-boilerplate")

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v: this is the shape an operator is expected to fill in, so it has to "+
			"be accepted without also demanding the keys that carry defaults", err)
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
