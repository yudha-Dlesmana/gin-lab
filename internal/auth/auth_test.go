package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"

	"github.com/golang-jwt/jwt/v5"
)

const (
	testIssuer   = "https://idp.test/"
	testAudience = "gin-boilerplate"
	testSubject  = "user-42"
)

var (
	keyA   = sync.OnceValue(generateKey)
	keyB   = sync.OnceValue(generateKey)
	rogue  = sync.OnceValue(generateKey)
	keyGen sync.Mutex
)

func generateKey() *rsa.PrivateKey {
	keyGen.Lock()
	defer keyGen.Unlock()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic("auth_test: generate key: " + err.Error())
	}

	return key
}

func silenceLogs(t *testing.T) {
	t.Helper()

	prev := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(prev) })
}

type jwkEntry struct {
	kid string
	pub *rsa.PublicKey
}

func jwksBody(t *testing.T, entries ...jwkEntry) []byte {
	t.Helper()

	keys := make([]map[string]string, 0, len(entries))
	for _, e := range entries {
		keys = append(keys, map[string]string{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"kid": e.kid,
			"n":   base64.RawURLEncoding.EncodeToString(e.pub.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(e.pub.E)).Bytes()),
		})
	}

	body, err := json.Marshal(map[string]any{"keys": keys})
	if err != nil {
		t.Fatalf("marshal jwks: %v", err)
	}

	return body
}

type jwksServer struct {
	*httptest.Server
	mu   sync.Mutex
	body []byte
	hits int
}

func newJWKS(t *testing.T, entries ...jwkEntry) *jwksServer {
	t.Helper()

	s := &jwksServer{body: jwksBody(t, entries...)}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		body := s.body
		s.hits++
		s.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(s.Close)

	return s
}

func (s *jwksServer) rotate(t *testing.T, entries ...jwkEntry) {
	t.Helper()

	body := jwksBody(t, entries...)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.body = body
}

func (s *jwksServer) requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.hits
}

func newVerifier(t *testing.T, url string, algorithms ...string) *Verifier {
	t.Helper()

	if len(algorithms) == 0 {
		algorithms = []string{"RS256"}
	}

	v, err := New(config.AuthConfig{
		Enabled:    true,
		JWKSURL:    url,
		Issuer:     testIssuer,
		Audience:   testAudience,
		Algorithms: algorithms,
	})
	if err != nil {
		t.Fatalf("auth.New: %v", err)
	}
	t.Cleanup(func() { _ = v.Close() })

	return v
}

func claims(mods ...func(jwt.MapClaims)) jwt.MapClaims {
	c := jwt.MapClaims{
		"iss": testIssuer,
		"aud": testAudience,
		"sub": testSubject,
		"iat": time.Now().Add(-time.Minute).Unix(),
		"exp": time.Now().Add(time.Hour).Unix(),
	}
	for _, m := range mods {
		m(c)
	}

	return c
}

func signRS256(t *testing.T, key *rsa.PrivateKey, kid string, c jwt.MapClaims) string {
	t.Helper()

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
	token.Header["kid"] = kid

	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	return signed
}

func TestVerifyAcceptsATokenSignedByAKeyInTheSet(t *testing.T) {
	silenceLogs(t)

	jwks := newJWKS(t, jwkEntry{kid: "A", pub: &keyA().PublicKey})
	v := newVerifier(t, jwks.URL)

	sub, err := v.Verify(context.Background(), signRS256(t, keyA(), "A", claims()))
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if sub != testSubject {
		t.Errorf("sub = %q, want %q", sub, testSubject)
	}
}

func TestVerifyRejectsATokenSignedByAnotherKey(t *testing.T) {
	silenceLogs(t)

	jwks := newJWKS(t, jwkEntry{kid: "A", pub: &keyA().PublicKey})
	v := newVerifier(t, jwks.URL)

	raw := signRS256(t, rogue(), "A", claims())

	_, err := v.Verify(context.Background(), raw)
	if err == nil {
		t.Fatal("a token signed by a key the issuer never published was accepted")
	}
	if !errors.Is(err, jwt.ErrTokenSignatureInvalid) {
		t.Errorf("err = %v, want a signature failure", err)
	}
}

func TestVerifyRejectsTheWrongAudience(t *testing.T) {
	silenceLogs(t)

	jwks := newJWKS(t, jwkEntry{kid: "A", pub: &keyA().PublicKey})
	v := newVerifier(t, jwks.URL)

	raw := signRS256(t, keyA(), "A", claims(func(c jwt.MapClaims) {
		c["aud"] = "another-service"
	}))

	if _, err := v.Verify(context.Background(), raw); err == nil {
		t.Fatal("a token minted for another service was accepted: a valid signature alone says " +
			"the issuer wrote it, not that it was written for us")
	}
}

func TestVerifyRejectsTheWrongIssuer(t *testing.T) {
	silenceLogs(t)

	jwks := newJWKS(t, jwkEntry{kid: "A", pub: &keyA().PublicKey})
	v := newVerifier(t, jwks.URL)

	raw := signRS256(t, keyA(), "A", claims(func(c jwt.MapClaims) {
		c["iss"] = "https://attacker.test/"
	}))

	if _, err := v.Verify(context.Background(), raw); err == nil {
		t.Fatal("a token claiming another issuer was accepted")
	}
}

func TestVerifyRejectsAnExpiredToken(t *testing.T) {
	silenceLogs(t)

	jwks := newJWKS(t, jwkEntry{kid: "A", pub: &keyA().PublicKey})
	v := newVerifier(t, jwks.URL)

	raw := signRS256(t, keyA(), "A", claims(func(c jwt.MapClaims) {
		c["exp"] = time.Now().Add(-time.Hour).Unix()
	}))

	_, err := v.Verify(context.Background(), raw)
	if err == nil {
		t.Fatal("an expired token was accepted")
	}
	if !errors.Is(err, jwt.ErrTokenExpired) {
		t.Errorf("err = %v, want an expiry failure", err)
	}
}

func TestVerifyToleratesClockSkewWithinTheLeeway(t *testing.T) {
	silenceLogs(t)

	jwks := newJWKS(t, jwkEntry{kid: "A", pub: &keyA().PublicKey})
	v := newVerifier(t, jwks.URL)

	raw := signRS256(t, keyA(), "A", claims(func(c jwt.MapClaims) {
		c["exp"] = time.Now().Add(-leeway / 2).Unix()
	}))

	if _, err := v.Verify(context.Background(), raw); err != nil {
		t.Errorf("Verify: %v\na token %v past its exp must still pass: the pod's clock and the "+
			"issuer's drift apart, and a strict exp turns that drift into random 401s",
			err, leeway/2)
	}
}

func TestVerifyRejectsATokenWithNoExpiry(t *testing.T) {
	silenceLogs(t)

	jwks := newJWKS(t, jwkEntry{kid: "A", pub: &keyA().PublicKey})
	v := newVerifier(t, jwks.URL)

	raw := signRS256(t, keyA(), "A", claims(func(c jwt.MapClaims) {
		delete(c, "exp")
	}))

	if _, err := v.Verify(context.Background(), raw); err == nil {
		t.Fatal("a token with no exp was accepted: it never stops being valid, and nothing " +
			"downstream can revoke it")
	}
}

func TestVerifyRejectsATokenWithNoSubject(t *testing.T) {
	silenceLogs(t)

	jwks := newJWKS(t, jwkEntry{kid: "A", pub: &keyA().PublicKey})
	v := newVerifier(t, jwks.URL)

	raw := signRS256(t, keyA(), "A", claims(func(c jwt.MapClaims) {
		delete(c, "sub")
	}))

	_, err := v.Verify(context.Background(), raw)
	if !errors.Is(err, ErrNoSubject) {
		t.Errorf("err = %v, want ErrNoSubject: the middleware has nothing to put in reqctx, and "+
			"an authenticated request with no identity is worse than a rejected one", err)
	}
}

func TestVerifyRejectsAlgorithmConfusion(t *testing.T) {
	silenceLogs(t)

	jwks := newJWKS(t, jwkEntry{kid: "A", pub: &keyA().PublicKey})
	v := newVerifier(t, jwks.URL)

	secret, err := x509.MarshalPKIXPublicKey(&keyA().PublicKey)
	if err != nil {
		t.Fatalf("marshal public key: %v", err)
	}

	forged := jwt.NewWithClaims(jwt.SigningMethodHS256, claims())
	forged.Header["kid"] = "A"

	raw, err := forged.SignedString(secret)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	before := jwks.requests()

	_, err = v.Verify(context.Background(), raw)
	if err == nil {
		t.Fatal("a token signed with the issuer's public key as an HMAC secret was accepted: " +
			"the public key is public, so anyone can mint one")
	}
	if !strings.Contains(err.Error(), "signing method") {
		t.Errorf("err = %v, want a rejection naming the signing method: any other reason means "+
			"the token got past WithValidMethods and was stopped by luck further in", err)
	}
	if got := jwks.requests(); got != before {
		t.Errorf("the JWK Set was fetched %d extra times: the algorithm is checked before the "+
			"key is looked up, so a forged alg never reaches the network", got-before)
	}
}

func TestKeyRotationIsPickedUpWithoutARestart(t *testing.T) {
	silenceLogs(t)

	jwks := newJWKS(t, jwkEntry{kid: "A", pub: &keyA().PublicKey})
	v := newVerifier(t, jwks.URL)

	if _, err := v.Verify(context.Background(), signRS256(t, keyA(), "A", claims())); err != nil {
		t.Fatalf("Verify with the original key: %v", err)
	}

	jwks.rotate(t, jwkEntry{kid: "B", pub: &keyB().PublicKey})

	sub, err := v.Verify(context.Background(), signRS256(t, keyB(), "B", claims()))
	if err != nil {
		t.Fatalf("Verify after rotation: %v\nan unknown kid must trigger a fetch, otherwise "+
			"every pod rejects every token until it is restarted", err)
	}
	if sub != testSubject {
		t.Errorf("sub = %q, want %q", sub, testSubject)
	}
}

func TestARevokedKeyStopsVerifyingAfterTheSetIsReplaced(t *testing.T) {
	silenceLogs(t)

	jwks := newJWKS(t, jwkEntry{kid: "A", pub: &keyA().PublicKey})
	v := newVerifier(t, jwks.URL)

	if _, err := v.Verify(context.Background(), signRS256(t, keyA(), "A", claims())); err != nil {
		t.Fatalf("Verify with the original key: %v", err)
	}

	jwks.rotate(t, jwkEntry{kid: "B", pub: &keyB().PublicKey})

	if _, err := v.Verify(context.Background(), signRS256(t, keyB(), "B", claims())); err != nil {
		t.Fatalf("Verify after rotation: %v", err)
	}

	if _, err := v.Verify(context.Background(), signRS256(t, keyA(), "A", claims())); err == nil {
		t.Fatal("the withdrawn key still verifies: the refresh replaces the cache rather than " +
			"adding to it, so a revoked key must stop working once the set is re-read")
	}
}

func TestAnUnreachableJWKSDoesNotStopStartup(t *testing.T) {
	silenceLogs(t)

	dead := httptest.NewServer(http.NotFoundHandler())
	url := dead.URL
	dead.Close()

	v, err := New(config.AuthConfig{
		Enabled:    true,
		JWKSURL:    url,
		Issuer:     testIssuer,
		Audience:   testAudience,
		Algorithms: []string{"RS256"},
	})
	if err != nil {
		t.Fatalf("auth.New: %v\nan identity provider that is down must not stop the process: "+
			"the pod fails readiness instead, and recovers on its own when the provider returns",
			err)
	}
	t.Cleanup(func() { _ = v.Close() })

	if err := v.Ping(context.Background()); err == nil {
		t.Error("Ping succeeded with no keys loaded: readiness would report up while the pod " +
			"cannot verify a single token")
	}
}

func TestVerifyReportsUnavailableRatherThanUnauthorizedWhenTheJWKSNeverLoaded(t *testing.T) {
	silenceLogs(t)

	dead := httptest.NewServer(http.NotFoundHandler())
	url := dead.URL
	dead.Close()

	v, err := New(config.AuthConfig{
		Enabled:    true,
		JWKSURL:    url,
		Issuer:     testIssuer,
		Audience:   testAudience,
		Algorithms: []string{"RS256"},
	})
	if err != nil {
		t.Fatalf("auth.New: %v", err)
	}
	t.Cleanup(func() { _ = v.Close() })

	_, err = v.Verify(context.Background(), signRS256(t, keyA(), "A", claims()))
	if !apperror.IsCode(err, apperror.CodeUnavailable) {
		t.Errorf("err = %v, want %s: the caller's token is not the broken thing, and a 401 tells "+
			"them to fetch a new one that will fail exactly the same way",
			err, apperror.CodeUnavailable)
	}
}

func TestPingSucceedsOnceTheKeySetIsLoaded(t *testing.T) {
	silenceLogs(t)

	jwks := newJWKS(t, jwkEntry{kid: "A", pub: &keyA().PublicKey})
	v := newVerifier(t, jwks.URL)

	if err := v.Ping(context.Background()); err != nil {
		t.Errorf("Ping: %v", err)
	}
	if v.Name() != "jwks" {
		t.Errorf("Name() = %q, want %q", v.Name(), "jwks")
	}
}
