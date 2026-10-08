package auth

import (
	"errors"

	"github.com/golang-jwt/jwt/v5"
)

const (
	ReasonMissing   = "missing"
	ReasonMalformed = "malformed"
	ReasonSignature = "signature"
	ReasonAudience  = "audience"
	ReasonIssuer    = "issuer"
	ReasonExpired   = "expired"
	ReasonOther     = "other"
)

func Reason(err error) string {
	switch {
	case errors.Is(err, jwt.ErrTokenInvalidAudience):
		return ReasonAudience
	case errors.Is(err, jwt.ErrTokenInvalidIssuer):
		return ReasonIssuer
	case errors.Is(err, jwt.ErrTokenSignatureInvalid),
		errors.Is(err, jwt.ErrTokenUnverifiable):
		return ReasonSignature
	case errors.Is(err, jwt.ErrTokenMalformed):
		return ReasonMalformed
	case errors.Is(err, jwt.ErrTokenExpired),
		errors.Is(err, jwt.ErrTokenNotValidYet):
		return ReasonExpired
	default:
		return ReasonOther
	}

}
