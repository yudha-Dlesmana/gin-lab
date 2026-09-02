package router_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis_rate/v10"

	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/http/middleware"
	. "gin-boilerplate/internal/http/router"
)

const (
	peerAddr   = "10.0.0.9:41234"
	peerIP     = "10.0.0.9"
	forgedIP   = "203.0.113.7"
	peerCIDR   = "10.0.0.0/8"
	brokenCIDR = "not-a-cidr"
)

type clientIPModule struct{}

func (clientIPModule) Prefix() string { return "/whoami" }

func (clientIPModule) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })
}

func clientIPSeenBy(t *testing.T, engine *gin.Engine, forwardedFor string) string {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/whoami", nil)
	req.RemoteAddr = peerAddr
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	return rec.Body.String()
}

func proxyEngine(t *testing.T, proxies []string) *gin.Engine {
	t.Helper()

	return mustEngine(t, Options{
		Config:         config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:            []Registrar{clientIPModule{}},
		TrustedProxies: proxies,
	})
}

func TestAForgedForwardedForIsIgnoredWhileNoProxyIsTrusted(t *testing.T) {
	silenceLogs(t)

	engine := proxyEngine(t, nil)

	if got := clientIPSeenBy(t, engine, forgedIP); got != peerIP {
		t.Errorf("ClientIP = %q, want %q: with TRUSTED_PROXIES unset anyone could name their own "+
			"address, and the rate limiter keys on it", got, peerIP)
	}
}

func TestAnEmptyTrustedProxyListBehavesLikeNoListAtAll(t *testing.T) {
	silenceLogs(t)

	engine := proxyEngine(t, []string{})

	if got := clientIPSeenBy(t, engine, forgedIP); got != peerIP {
		t.Errorf("ClientIP = %q, want %q: an unset key parses to an empty slice rather than nil, "+
			"and the two must not behave differently", got, peerIP)
	}
}

func TestForwardedForIsHonouredOnceTheProxyIsTrusted(t *testing.T) {
	silenceLogs(t)

	engine := proxyEngine(t, []string{peerCIDR})

	if got := clientIPSeenBy(t, engine, forgedIP); got != forgedIP {
		t.Errorf("ClientIP = %q, want %q: behind an ingress every request arrives from the "+
			"ingress address, so without this one bucket holds every anonymous caller",
			got, forgedIP)
	}
}

func TestAMalformedProxyStopsStartup(t *testing.T) {
	_, err := NewEngine(Options{
		Config:         config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:            []Registrar{clientIPModule{}},
		TrustedProxies: []string{brokenCIDR},
	})

	if err == nil {
		t.Fatal("a malformed entry was accepted: gin keeps whatever it parsed and returns the " +
			"error, so discarding it leaves a half-configured trust list and nothing says so")
	}
	if !strings.Contains(err.Error(), brokenCIDR) {
		t.Errorf("err = %v, want the offending entry named", err)
	}
}

func TestAMalformedProxyAfterAValidOneStillStopsStartup(t *testing.T) {
	_, err := NewEngine(Options{
		Config:         config.AppConfig{Env: "production", Name: "gin-boilerplate"},
		API:            []Registrar{clientIPModule{}},
		TrustedProxies: []string{peerCIDR, brokenCIDR},
	})

	if err == nil {
		t.Fatal("only the entries before the broken one were kept, and the process started: this " +
			"is the shape the failure actually takes, and it is invisible in every log")
	}
}

func TestTheAdminEngineTrustsNoProxy(t *testing.T) {
	silenceLogs(t)

	admin := NewAdmin([]Registrar{clientIPModule{}})

	req := httptest.NewRequest(http.MethodGet, "/whoami", nil)
	req.RemoteAddr = peerAddr
	req.Header.Set("X-Forwarded-For", forgedIP)

	rec := httptest.NewRecorder()
	admin.ServeHTTP(rec, req)

	if got := rec.Body.String(); got != peerIP {
		t.Errorf("ClientIP = %q, want %q: kubelet reaches the pod directly, so there is no proxy "+
			"to trust and no reason for the admin engine to read the header", got, peerIP)
	}
}

// addressKeyedLimit keys on the client address on purpose: the production key func stops at the
// subject, and what this test is about is which address the engine believes, not which key the
// limiter chooses.
func addressKeyedLimit(l middleware.Limiter) *middleware.RateLimitOptions {
	return &middleware.RateLimitOptions{
		Limiter: l,
		Limit:   redis_rate.Limit{Rate: 100, Burst: 50, Period: time.Second},
		Key:     func(c *gin.Context) string { return "gin-boilerplate:ip:" + c.ClientIP() },
	}
}

func TestTheLimiterBucketFollowsTheTrustedAddress(t *testing.T) {
	silenceLogs(t)

	untrusted := &stubLimiter{allowed: 1}
	trusted := &stubLimiter{allowed: 1}

	engines := map[*stubLimiter][]string{untrusted: nil, trusted: {peerCIDR}}
	for l, proxies := range engines {
		engine := mustEngine(t, Options{
			Config:         config.AppConfig{Env: "production", Name: "gin-boilerplate"},
			API:            []Registrar{clientIPModule{}},
			TrustedProxies: proxies,
			RateLimit:      addressKeyedLimit(l),
		})

		req := httptest.NewRequest(http.MethodGet, "/api/v1/whoami", nil)
		req.RemoteAddr = peerAddr
		req.Header.Set("X-Forwarded-For", forgedIP)
		engine.ServeHTTP(httptest.NewRecorder(), req)
	}

	if len(untrusted.keys) != 1 || !strings.HasSuffix(untrusted.keys[0], peerIP) {
		t.Errorf("untrusted keys = %v, want one ending in %q: a forged header must not choose "+
			"which bucket a caller spends", untrusted.keys, peerIP)
	}
	if len(trusted.keys) != 1 || !strings.HasSuffix(trusted.keys[0], forgedIP) {
		t.Errorf("trusted keys = %v, want one ending in %q: behind a trusted ingress the caller "+
			"behind it is the one being limited, not the ingress", trusted.keys, forgedIP)
	}
}
