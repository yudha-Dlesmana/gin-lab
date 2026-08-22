package config_test

import (
	"strings"
	"testing"

	. "gin-boilerplate/internal/config"
)

func TestAServiceWithoutObjectStorageStillBoots(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Minio.Enabled {
		t.Error("MINIO_ENABLED defaults to true: a service that stores no files would still " +
			"probe a bucket at boot and fail when there is no object storage to reach")
	}
}

// Every MINIO_* key names something only the operator knows: there is no standard
// endpoint, no standard credentials, and a default bucket name would silently send
// production writes into a bucket called "boilerplate".
func TestEnablingMinioDemandsItsConnectionDetails(t *testing.T) {
	filled := map[string]string{
		"MINIO_ENDPOINT":   "minio:9000",
		"MINIO_ACCESS_KEY": "access",
		"MINIO_SECRET_KEY": secretValue,
		"MINIO_BUCKET":     "invoices",
		"MINIO_USE_SSL":    "true",
	}

	for missing := range filled {
		t.Run(missing, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv("MINIO_ENABLED", "true")

			for key, value := range filled {
				if key == missing {
					continue
				}
				t.Setenv(key, value)
			}

			_, err := Load(version)
			if err == nil {
				t.Fatalf("Load() = nil with %s unset: the bucket probe runs against an address "+
					"nobody supplied, and the pod dies in its readiness probe instead of at boot", missing)
			}
			if !strings.Contains(err.Error(), missing) {
				t.Errorf("error = %q, want it to name %s", err, missing)
			}
		})
	}
}

func TestAllTheMinioDetailsTogetherAreEnough(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("MINIO_ENABLED", "true")
	t.Setenv("MINIO_ENDPOINT", "minio:9000")
	t.Setenv("MINIO_ACCESS_KEY", "access")
	t.Setenv("MINIO_SECRET_KEY", secretValue)
	t.Setenv("MINIO_BUCKET", "invoices")
	t.Setenv("MINIO_USE_SSL", "true")

	cfg, err := Load(version)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if !cfg.Minio.Enabled {
		t.Error("Enabled = false after MINIO_ENABLED=true")
	}
	if !cfg.Minio.Secure() {
		t.Error("Secure() = false after MINIO_USE_SSL=true: the value written down is what " +
			"decides whether object traffic leaves the pod in plaintext, so a spelling the " +
			"config folds into false has to be rejected, not accepted")
	}
}
