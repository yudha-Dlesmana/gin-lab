package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"
)

const (
	fetchTimeout    = 5 * time.Second
	refreshInterval = 15 * time.Minute
	rotationWait    = 3 * time.Second
	leeway          = 30 * time.Second
)

var (
	ErrNoSubject = errors.New("token has no subject")
)

type Verifier struct {
	keys   keyfunc.Keyfunc
	parser *jwt.Parser
	cancel context.CancelFunc
}

func New(cfg config.AuthConfig) (*Verifier, error) {
	ctx, cancel := context.WithCancel(context.Background())

	keys, err := keyfunc.NewDefaultOverrideCtx(ctx, []string{cfg.JWKSURL}, keyfunc.Override{
		HTTPTimeout:      fetchTimeout,
		RefreshInterval:  refreshInterval,
		RateLimitWaitMax: rotationWait,
		RefreshErrorHandlerFunc: func(u string) func(context.Context, error) {
			return func(ctx context.Context, err error) {
				slog.WarnContext(ctx, "jwks refresh failed",
					slog.String("url", u),
					slog.String("error", err.Error()))
			}
		},
	})
	if err != nil {
		cancel()

		return nil, fmt.Errorf("jwks %s: %w", cfg.JWKSURL, err)
	}

	parser := jwt.NewParser(
		jwt.WithValidMethods(cfg.Algorithms),
		jwt.WithIssuer(cfg.Issuer),
		jwt.WithAudience(cfg.Audience),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(leeway),
	)

	return &Verifier{keys: keys, parser: parser, cancel: cancel}, nil
}

func (v *Verifier) Verify(ctx context.Context, raw string) (string, error) {
	token, err := v.parser.Parse(raw, v.keys.KeyfuncCtx(ctx))
	if err != nil {
		if v.Ping(ctx) != nil {
			return "", apperror.Unavailable("identity provider unavailable", err)
		}
		return "", err
	}

	sub, err := token.Claims.GetSubject()
	if err != nil {
		return "", fmt.Errorf("read sub: %w", err)
	}
	if sub == "" {
		return "", ErrNoSubject
	}

	return sub, nil
}

func (v *Verifier) Name() string { return "jwks" }

func (v *Verifier) Ping(ctx context.Context) error {
	set, err := v.keys.VerificationKeySet(ctx)
	if err != nil {
		return err
	}
	if len(set.Keys) == 0 {
		return errors.New("no keys in the JWK set")
	}

	return nil
}

func (v *Verifier) Close() error {
	v.cancel()

	return nil
}
