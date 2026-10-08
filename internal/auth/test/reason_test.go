package auth_test

import (
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	. "gin-boilerplate/internal/auth"
)

const (
	reasonIssuer   = "https://idp.test/"
	reasonAudience = "reason-audience"
)

// reasonParser mirrors the parser internal/auth builds: the same options, so the errors fed to
// Reason are the ones a real rejection produces. A hand-written `errors.New("token is expired")`
// would pass every assertion here and prove nothing.
func reasonParser() *jwt.Parser {
	return jwt.NewParser(
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithIssuer(reasonIssuer),
		jwt.WithAudience(reasonAudience),
		jwt.WithExpirationRequired(),
	)
}

func signedWith(t *testing.T, key *rsa.PrivateKey, claims jwt.MapClaims) string {
	t.Helper()

	raw, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	return raw
}

func validClaims() jwt.MapClaims {
	return jwt.MapClaims{
		"iss": reasonIssuer,
		"aud": reasonAudience,
		"sub": "user-1",
		"iat": time.Now().Add(-time.Minute).Unix(),
		"exp": time.Now().Add(time.Hour).Unix(),
	}
}

// parseError runs the real parser and hands back the error it produced.
func parseError(t *testing.T, raw string, key *rsa.PrivateKey) error {
	t.Helper()

	_, err := reasonParser().Parse(raw, func(*jwt.Token) (any, error) { return &key.PublicKey, nil })
	if err == nil {
		t.Fatal("the parser accepted the token, so there is no error to classify")
	}

	return err
}

func TestEveryRejectionGetsItsOwnLabel(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	cases := []struct {
		name  string
		claim func(jwt.MapClaims)
		sign  *rsa.PrivateKey
		raw   string
		want  string
	}{
		{
			name:  "expired",
			claim: func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() },
			want:  ReasonExpired,
		},
		{
			name:  "not yet valid",
			claim: func(c jwt.MapClaims) { c["nbf"] = time.Now().Add(time.Hour).Unix() },
			want:  ReasonExpired,
		},
		{
			name:  "wrong audience",
			claim: func(c jwt.MapClaims) { c["aud"] = "someone-else" },
			want:  ReasonAudience,
		},
		{
			name:  "wrong issuer",
			claim: func(c jwt.MapClaims) { c["iss"] = "https://another.idp/" },
			want:  ReasonIssuer,
		},
		{
			name: "signed by another key",
			sign: other,
			want: ReasonSignature,
		},
		{
			name: "not a token at all",
			raw:  "not-a-jwt",
			want: ReasonMalformed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := tc.raw
			if raw == "" {
				claims := validClaims()
				if tc.claim != nil {
					tc.claim(claims)
				}
				signer := key
				if tc.sign != nil {
					signer = tc.sign
				}
				raw = signedWith(t, signer, claims)
			}

			if got := Reason(parseError(t, raw, key)); got != tc.want {
				t.Errorf("Reason = %q, want %q: the alert selects on this label, so a rejection "+
					"filed under the wrong one is a rejection the alert cannot see", got, tc.want)
			}
		})
	}
}

// The validator collects every failed check and returns them joined (jwt/v5 validator.go), so a
// token can be expired AND carry the wrong audience at once. Order of the switch decides which
// label wins, and the configuration faults have to win: an operator reading "expired" looks at
// the client, an operator reading "audience" looks at their own deployment.
func TestAConfigurationFaultOutranksAnExpiredToken(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	claims := validClaims()
	claims["exp"] = time.Now().Add(-time.Hour).Unix()
	claims["aud"] = "someone-else"

	err = parseError(t, signedWith(t, key, claims), key)
	if !errors.Is(err, jwt.ErrTokenExpired) || !errors.Is(err, jwt.ErrTokenInvalidAudience) {
		t.Fatalf("the parser reported only one fault (%v), so this test no longer covers the "+
			"joined-error case it was written for", err)
	}

	if got := Reason(err); got != ReasonAudience {
		t.Errorf("Reason = %q, want %q: with both faults present the label follows whichever "+
			"case the switch reaches first, and expiry is the one that says nothing is wrong "+
			"with the deployment", got, ReasonAudience)
	}
}

func TestAnUnknownErrorIsNotFiledUnderAKnownReason(t *testing.T) {
	if got := Reason(errors.New("database is on fire")); got != ReasonOther {
		t.Errorf("Reason = %q, want %q: anything that is not a token fault must land in the one "+
			"bucket nobody alerts on", got, ReasonOther)
	}
	if got := Reason(ErrNoSubject); got != ReasonOther {
		t.Errorf("Reason(ErrNoSubject) = %q, want %q", got, ReasonOther)
	}
}
