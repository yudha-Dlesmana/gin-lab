package app_test

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/minio/minio-go/v7"
	"github.com/redis/go-redis/v9"

	. "gin-boilerplate/internal/app"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/messaging"
	"gin-boilerplate/internal/metrics"
)

var featureLine = regexp.MustCompile(`app_feature_enabled\{feature="([^"]*)"\} (\S+)`)

func jwksServer(t *testing.T) string {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"keys":[]}`))
	}))
	t.Cleanup(srv.Close)

	return srv.URL
}

// featureGauges reads the gauges for a config with nothing connected. Features
// whose gauge reads the wiring rather than the config need connectedGauges.
func featureGauges(t *testing.T, cfg config.Config) map[string]float64 {
	t.Helper()

	return connectedGauges(t, cfg, NewConnections(ConnSpec{}))
}

func connectedGauges(t *testing.T, cfg config.Config, c *Connections) map[string]float64 {
	t.Helper()
	gin.SetMode(gin.TestMode)

	a := NewApp(AppSpec{})
	mod, err := a.BuildModules(c, cfg, metrics.New())
	if err != nil {
		t.Fatalf("buildModules: %v", err)
	}
	t.Cleanup(func() {
		for _, c := range a.Closers() {
			_ = c()
		}
	})

	h := metrics.NewHandler(mod.Metrics())
	engine := gin.New()
	h.RegisterRoutes(engine.Group("/").Group(h.Prefix()))

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d, want %d", rec.Code, http.StatusOK)
	}

	out := make(map[string]float64)
	for _, m := range featureLine.FindAllStringSubmatch(rec.Body.String(), -1) {
		v, err := strconv.ParseFloat(m[2], 64)
		if err != nil {
			t.Fatalf("value of feature=%q is %q: %v", m[1], m[2], err)
		}
		out[m[1]] = v
	}
	if len(out) == 0 {
		t.Fatal("the scrape carries no app_feature_enabled at all")
	}

	return out
}

func TestNothingOptionalIsReportedAsWiredWhenEverythingIsOff(t *testing.T) {
	for feature, v := range featureGauges(t, config.Config{}) {
		if v != 0 {
			t.Errorf("%s = %v with an empty config, want 0", feature, v)
		}
	}
}

func TestEachToggleLightsUpItsOwnFeatureAndNoOther(t *testing.T) {
	cases := map[string]struct {
		cfg   func(*testing.T, *config.Config)
		conns *Connections
		want  string
	}{
		"auth": {
			want: "auth",
			cfg: func(t *testing.T, c *config.Config) {
				c.Auth = config.AuthConfig{
					Enabled:    true,
					JWKSURL:    jwksServer(t),
					Issuer:     "https://idp.test/",
					Audience:   "gin-boilerplate",
					Algorithms: []string{"RS256"},
				}
			},
		},
		"ratelimit": {
			want: "ratelimit",
			cfg: func(_ *testing.T, c *config.Config) {
				c.RateLimit = config.RateLimitConfig{Enabled: true, RPS: 10, Burst: 10}
			},
		},
		"rabbitmq": {
			want:  "rabbitmq",
			cfg:   func(_ *testing.T, _ *config.Config) {},
			conns: NewConnections(ConnSpec{Rabbit: messaging.New(messaging.Options{})}),
		},
		"redis": {
			want:  "redis",
			cfg:   func(_ *testing.T, _ *config.Config) {},
			conns: NewConnections(ConnSpec{Redis: redis.NewClient(&redis.Options{})}),
		},
		"minio": {
			want:  "minio",
			cfg:   func(_ *testing.T, _ *config.Config) {},
			conns: NewConnections(ConnSpec{Minio: &minio.Client{}}),
		},
		"tracing": {
			want: "tracing",
			cfg: func(_ *testing.T, c *config.Config) {
				c.Tracing = config.TracingConfig{Endpoint: "http://tempo:4318"}
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var cfg config.Config
			tc.cfg(t, &cfg)

			conns := tc.conns
			if conns == nil {
				conns = NewConnections(ConnSpec{})
			}

			got := connectedGauges(t, cfg, conns)
			if got[tc.want] != 1 {
				t.Errorf("%s = %v after its own toggle was set, want 1: the gauge is reading "+
					"something other than the thing it is named after", tc.want, got[tc.want])
			}
			for feature, v := range got {
				if feature != tc.want && v != 0 {
					t.Errorf("%s = %v while only %s was enabled, want 0: the two arguments are "+
						"crossed, and every dashboard reads the wrong feature", feature, v, tc.want)
				}
			}
		})
	}
}
