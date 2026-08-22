package config_test

import (
	"strings"
	"testing"

	. "gin-boilerplate/internal/config"
)

// redisDetails is the whole shape an operator fills in to switch Redis on. No
// REDIS_* key carries a default: the values live in .env.example and in the
// ConfigMap, where a reader can see them, rather than in a fallback inside Load.
var redisDetails = map[string]string{
	"REDIS_HOST":          "redis",
	"REDIS_PORT":          "6379",
	"REDIS_DIAL_TIMEOUT":  "2s",
	"REDIS_READ_TIMEOUT":  "200ms",
	"REDIS_WRITE_TIMEOUT": "200ms",
	"REDIS_POOL_SIZE":     "20",
}

func TestAServiceWithoutRedisStillBoots(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v: none of the REDIS_* keys may be demanded while Redis is off, or a "+
			"service that caches nothing still cannot start", err)
	}

	if cfg.Redis.Enabled {
		t.Error("REDIS_ENABLED defaults to true: a fresh clone would refuse to start until " +
			"someone runs a Redis")
	}
}

func TestEnablingRedisDemandsItsConnectionDetails(t *testing.T) {
	for missing := range redisDetails {
		t.Run(missing, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("REDIS_ENABLED", "true")

			for key, value := range redisDetails {
				if key == missing {
					continue
				}
				t.Setenv(key, value)
			}

			_, err := Load(version)
			if err == nil {
				t.Fatalf("Load() = nil with %s unset: a fallback here would let the pod start and "+
					"talk to something nobody chose, which is worse than not starting", missing)
			}
			if !strings.Contains(err.Error(), missing) {
				t.Errorf("error = %q, want it to name %s", err, missing)
			}
		})
	}
}

func TestAllTheRedisDetailsTogetherAreEnough(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("REDIS_ENABLED", "true")

	for key, value := range redisDetails {
		t.Setenv(key, value)
	}

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v: this is the shape .env.example ships, so it has to be accepted "+
			"exactly as written", err)
	}

	if !cfg.Redis.Enabled {
		t.Error("Enabled = false after REDIS_ENABLED=true")
	}
}

func TestRateLimitingCannotBeSwitchedOnWithoutRedis(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("RATELIMIT_ENABLED", "true")
	t.Setenv("RATELIMIT_RPS", "10")
	t.Setenv("RATELIMIT_BURST", "10")

	_, err := Load(version)
	if err == nil {
		t.Fatal("Load() = nil with rate limiting on and Redis off: the limiter is built on a nil " +
			"client, and the first request through the middleware panics")
	}
	if !strings.Contains(err.Error(), "REDIS_ENABLED") {
		t.Errorf("error = %q, want it to name REDIS_ENABLED: the operator has to be told which "+
			"switch to flip, not just that something is wrong", err)
	}
}
