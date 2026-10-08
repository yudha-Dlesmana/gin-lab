package middleware_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/auth"
)

// authRejections records what the middleware would hand to the metric.
type authRejections struct {
	reasons []string
}

func (a *authRejections) AuthRejected(reason string) {
	a.reasons = append(a.reasons, reason)
}

func TestAMissingTokenIsCountedAsMissing(t *testing.T) {
	useCapture(t)

	_, _, counted := serveAuthRecorded(t, &fakeVerifier{}, nil, privateRequest(""), &authRejections{})

	if want := []string{auth.ReasonMissing}; !equalReasons(counted.reasons, want) {
		t.Errorf("reasons = %v, want %v: a request with no Authorization header is the most "+
			"common rejection there is, and leaving it uncounted hides whether a client stopped "+
			"sending the header at all", counted.reasons, want)
	}
}

func TestARejectedTokenIsCountedUnderItsOwnReason(t *testing.T) {
	useCapture(t)

	v := &fakeVerifier{err: jwt.ErrTokenInvalidAudience}
	_, _, counted := serveAuthRecorded(t, v, nil, privateRequest("Bearer abc"), &authRejections{})

	if want := []string{auth.ReasonAudience}; !equalReasons(counted.reasons, want) {
		t.Errorf("reasons = %v, want %v: the middleware must pass the verifier's error through "+
			"auth.Reason, not a label of its own", counted.reasons, want)
	}
}

// A dead identity provider answers 503, not 401. Counting it as a rejected token would make the
// configuration alert fire on an outage that has nothing to do with the token configuration.
func TestAnUnreachableProviderIsNotCountedAsARejection(t *testing.T) {
	useCapture(t)

	v := &fakeVerifier{err: apperror.Unavailable("identity provider unavailable", errors.New("dial"))}
	res, _, counted := serveAuthRecorded(t, v, nil, privateRequest("Bearer abc"), &authRejections{})

	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusServiceUnavailable)
	}
	if len(counted.reasons) != 0 {
		t.Errorf("reasons = %v, want none", counted.reasons)
	}
}

func TestASkippedRouteIsNeverCounted(t *testing.T) {
	useCapture(t)

	skip := func(*gin.Context) bool { return true }
	_, probe, counted := serveAuthRecorded(t, &fakeVerifier{}, skip, privateRequest(""), &authRejections{})

	if !probe.reached {
		t.Fatal("the handler never ran, so nothing was skipped")
	}
	if len(counted.reasons) != 0 {
		t.Errorf("reasons = %v, want none: a public route is not a rejection", counted.reasons)
	}
}

// Auth is wired with a recorder only when metrics exist. The nil here is a nil interface, which
// is what router.go builds; the branch that matters is the one inside Auth replacing it with a
// recorder that does nothing.
func TestAuthWorksWithoutARecorder(t *testing.T) {
	useCapture(t)

	res, _ := serveAuth(t, &fakeVerifier{err: jwt.ErrTokenExpired}, nil, privateRequest("Bearer abc"))

	if res.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want %d: a nil recorder must not change the answer, and must not "+
			"panic on the way to it", res.Code, http.StatusUnauthorized)
	}
}

func equalReasons(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}

	return true
}
