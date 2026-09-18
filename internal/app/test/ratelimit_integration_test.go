//go:build integration

package app_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis_rate/v10"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"

	. "gin-boilerplate/internal/app"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/reqctx"
)

const (
	probePath  = "/api/v1/no-such-route"
	testIssuer = "https://idp.integration/"
	testAud    = "gin-boilerplate"
)

func limitedConfig(t *testing.T, rps, burst int) config.Config {
	t.Helper()

	cfg := live
	cfg.App.Name = "ratelimit-" + t.Name()
	cfg.RateLimit = config.RateLimitConfig{Enabled: true, RPS: rps, Burst: burst}

	return cfg
}

// authedConfig turns auth on against a throwaway JWKS. The limiter keys on the JWT subject and
// nothing else, so a request without a verified token is skipped before Redis is ever asked —
// every test that expects a 429 has to carry one.
func authedConfig(t *testing.T, rps, burst int) (config.Config, *rsa.PrivateKey) {
	t.Helper()

	jwks, key := startJWKS(t)

	cfg := limitedConfig(t, rps, burst)
	cfg.Auth = config.AuthConfig{
		Enabled:    true,
		JWKSURL:    jwks,
		Issuer:     testIssuer,
		Audience:   testAud,
		Algorithms: []string{"RS256"},
	}

	return cfg, key
}

func newApp(t *testing.T, cfg config.Config) http.Handler {
	t.Helper()

	a, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = a.Shutdown(context.Background()) })

	return a.Server().Handler
}

func hit(h http.Handler, token, remoteAddr string) int {
	req := httptest.NewRequest(http.MethodGet, probePath, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if remoteAddr != "" {
		req.RemoteAddr = remoteAddr
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec.Code
}

func TestTheConfiguredLimitIsEnforcedByRedis(t *testing.T) {
	const burst = 5

	cfg, key := authedConfig(t, 5, burst)
	h := newApp(t, cfg)
	raw := token(t, key, "user-burst")

	var allowed, limited int
	for range 40 {
		if hit(h, raw, "") == http.StatusTooManyRequests {
			limited++

			continue
		}
		allowed++
	}

	if allowed < burst {
		t.Errorf("allowed = %d, want at least the burst of %d: the limiter is stricter than it "+
			"was configured to be", allowed, burst)
	}
	if limited == 0 {
		t.Fatalf("40 requests, none refused: either the Lua script never ran or the limiter " +
			"never reached router.Options — the unit tests cannot see either")
	}
}

func TestThe429CarriesTheEnvelopeAndARetryAfter(t *testing.T) {
	cfg, key := authedConfig(t, 1, 1)
	h := newApp(t, cfg)
	raw := token(t, key, "user-envelope")

	var rec *httptest.ResponseRecorder
	for range 10 {
		rec = httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, probePath, nil)
		req.Header.Set("Authorization", "Bearer "+raw)
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			break
		}
	}
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("never refused after 10 requests at 1 rps")
	}

	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	if envelope.Error.Code != "RATE_LIMITED" {
		t.Errorf("code = %q, want %q", envelope.Error.Code, "RATE_LIMITED")
	}

	retry := rec.Header().Get("Retry-After")
	if retry == "" || retry == "0" || retry == "-1" {
		t.Errorf("Retry-After = %q: a real GCRA wait is sub-second, and the header only accepts "+
			"whole seconds, so this is where rounding down would show up", retry)
	}
	if rec.Header().Get("RateLimit-Reset") == "" {
		t.Error("no RateLimit-Reset on the 429")
	}
}

// The other half of keying on the subject: an anonymous caller is not limited here at all. Per-IP
// limiting belongs to the ingress, and a limiter that fell back to the address would hand every
// client behind one NAT a single shared budget.
func TestAnAnonymousCallerIsNeverLimitedHere(t *testing.T) {
	h := newApp(t, limitedConfig(t, 1, 1))

	for i := range 20 {
		if got := hit(h, "", ""); got == http.StatusTooManyRequests {
			t.Fatalf("request %d without a subject was refused at 1 rps: the limiter keyed an "+
				"anonymous caller on something, and the only thing left to key on is the address",
				i+1)
		}
	}
}

func TestTwoSubjectsDoNotShareOneBudget(t *testing.T) {
	cfg, key := authedConfig(t, 2, 2)
	h := newApp(t, cfg)

	first := token(t, key, "user-1")
	second := token(t, key, "user-2")

	var exhausted bool
	for range 20 {
		if hit(h, first, "") == http.StatusTooManyRequests {
			exhausted = true

			break
		}
	}
	if !exhausted {
		t.Fatal("the first subject was never refused, so nothing was proven about the second")
	}

	if got := hit(h, second, ""); got == http.StatusTooManyRequests {
		t.Errorf("the second subject was refused straight away: one caller can spend everyone " +
			"else's budget, which turns the limit into a denial of service anyone can trigger")
	}
}

func TestOneSubjectSharesOneBudgetAcrossConnections(t *testing.T) {
	cfg, key := authedConfig(t, 2, 2)
	h := newApp(t, cfg)

	raw := token(t, key, "user-3")

	var exhausted bool
	for i := range 20 {
		addr := fmt.Sprintf("198.51.100.%d:40000", i+1)
		if hit(h, raw, addr) == http.StatusTooManyRequests {
			exhausted = true

			break
		}
	}

	if !exhausted {
		t.Error("one subject was never refused while moving between addresses: the key falls " +
			"back to the address even when a subject is present, and a client that reconnects " +
			"gets a fresh budget every time")
	}
}

func TestTheLimiterFailsOpenWhenRedisIsUnreachable(t *testing.T) {
	gin.SetMode(gin.TestMode)

	prev := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(prev) })

	dead := redis.NewClient(&redis.Options{
		Addr:        "127.0.0.1:1",
		DialTimeout: 200 * time.Millisecond,
	})
	t.Cleanup(func() { _ = dead.Close() })

	engine := gin.New()
	engine.Use(middleware.RateLimit(middleware.RateLimitOptions{
		Limiter: redis_rate.NewLimiter(dead),
		Limit:   redis_rate.Limit{Rate: 1, Burst: 1, Period: time.Second},
		Key:     middleware.SubjectOnly("failopen"),
	}))
	engine.GET(probePath, func(c *gin.Context) { c.Status(http.StatusOK) })

	for range 3 {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, probePath, nil)
		// A subject is what makes the limiter reach for Redis at all; without one the key is
		// empty, the middleware skips, and this test would pass without ever proving fail-open.
		req = req.WithContext(reqctx.WithSubject(req.Context(), "user-fail-open"))
		engine.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d: a limiter outage became a service outage",
				rec.Code, http.StatusOK)
		}
	}
}

func startJWKS(t *testing.T) (string, *rsa.PrivateKey) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	body, err := json.Marshal(map[string]any{
		"keys": []map[string]string{{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"kid": "integration",
			"n":   base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}},
	})
	if err != nil {
		t.Fatalf("marshal jwks: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	return srv.URL, key
}

func token(t *testing.T, key *rsa.PrivateKey, subject string) string {
	t.Helper()

	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": testIssuer,
		"aud": testAud,
		"sub": subject,
		"iat": time.Now().Add(-time.Minute).Unix(),
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	tok.Header["kid"] = "integration"

	signed, err := tok.SignedString(key)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	return signed
}
