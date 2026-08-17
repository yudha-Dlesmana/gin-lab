package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/http/reqctx"

	"github.com/gin-gonic/gin"
)

type fakeVerifier struct {
	sub   string
	err   error
	token string
	calls int
}

func (f *fakeVerifier) Verify(_ context.Context, token string) (string, error) {
	f.calls++
	f.token = token

	return f.sub, f.err
}

type handlerProbe struct {
	reached bool
	subject string
}

func serveAuth(
	t *testing.T,
	v Verifier,
	skip func(c *gin.Context) bool,
	req *http.Request,
) (*httptest.ResponseRecorder, *handlerProbe) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	probe := &handlerProbe{}
	handler := func(c *gin.Context) {
		probe.reached = true
		probe.subject = reqctx.Subject(c.Request.Context())
		c.Status(http.StatusOK)
	}

	engine := gin.New()
	engine.Use(RequestID(), Auth(v, skip))
	engine.GET("/api/v1/things", handler)
	engine.GET("/", handler)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	return rec, probe
}

func privateRequest(token string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/things", nil)
	if token != "" {
		req.Header.Set(HeaderAuthorization, token)
	}

	return req
}

func errorBodyOf(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()

	var envelope struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}

	return envelope.Error
}

func assertRejected(t *testing.T, rec *httptest.ResponseRecorder, probe *handlerProbe, status int, code apperror.Code) {
	t.Helper()

	if rec.Code != status {
		t.Errorf("status = %d, want %d", rec.Code, status)
	}
	if probe.reached {
		t.Error("the handler ran: a rejected request must never reach the route")
	}
	if got := errorBodyOf(t, rec)["code"]; got != string(code) {
		t.Errorf("code = %v, want %q", got, code)
	}
}

func TestAuthRejectsAMissingHeader(t *testing.T) {
	v := &fakeVerifier{sub: "user-42"}

	rec, probe := serveAuth(t, v, nil, privateRequest(""))

	assertRejected(t, rec, probe, http.StatusUnauthorized, apperror.CodeUnauthorized)
	if v.calls != 0 {
		t.Errorf("Verify called %d times: a request with no credentials is rejected before the "+
			"verifier is asked, so an unauthenticated flood never reaches the JWKS cache", v.calls)
	}
}

func TestAuthRejectsANonBearerScheme(t *testing.T) {
	v := &fakeVerifier{sub: "user-42"}

	rec, probe := serveAuth(t, v, nil, privateRequest("Basic dXNlcjpwYXNz"))

	assertRejected(t, rec, probe, http.StatusUnauthorized, apperror.CodeUnauthorized)
	if v.calls != 0 {
		t.Errorf("Verify called %d times with a Basic credential", v.calls)
	}
}

func TestAuthRejectsAnEmptyBearerToken(t *testing.T) {
	v := &fakeVerifier{sub: "user-42"}

	rec, probe := serveAuth(t, v, nil, privateRequest("Bearer   "))

	assertRejected(t, rec, probe, http.StatusUnauthorized, apperror.CodeUnauthorized)
	if v.calls != 0 {
		t.Errorf("Verify called %d times with an empty token: the empty string is not a token, "+
			"and handing it to the parser only moves the same rejection further in", v.calls)
	}
}

func TestAuthStripsTheSchemeBeforeVerifying(t *testing.T) {
	v := &fakeVerifier{sub: "user-42"}

	_, _ = serveAuth(t, v, nil, privateRequest("Bearer abc.def.ghi"))

	if v.token != "abc.def.ghi" {
		t.Errorf("verifier received %q, want %q: the scheme is not part of the token, and a "+
			"parser handed the whole header rejects every request", v.token, "abc.def.ghi")
	}
}

func TestAuthAcceptsACaseInsensitiveScheme(t *testing.T) {
	v := &fakeVerifier{sub: "user-42"}

	rec, probe := serveAuth(t, v, nil, privateRequest("bearer abc.def.ghi"))

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d: RFC 6750 makes the scheme case-insensitive, and some "+
			"clients send it lowercase", rec.Code, http.StatusOK)
	}
	if !probe.reached {
		t.Error("the handler never ran")
	}
}

func TestAuthPutsTheSubjectInTheRequestContext(t *testing.T) {
	v := &fakeVerifier{sub: "user-42"}

	rec, probe := serveAuth(t, v, nil, privateRequest("Bearer abc.def.ghi"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if probe.subject != "user-42" {
		t.Errorf("reqctx.Subject = %q, want %q: the subject reaches the handler through the "+
			"request context, not through gin's key-value store", probe.subject, "user-42")
	}
}

func TestAuthMapsAnUnknownErrorToUnauthorized(t *testing.T) {
	v := &fakeVerifier{err: errors.New("token signature is invalid")}

	rec, probe := serveAuth(t, v, nil, privateRequest("Bearer abc.def.ghi"))

	assertRejected(t, rec, probe, http.StatusUnauthorized, apperror.CodeUnauthorized)
}

func TestAuthDoesNotLeakTheVerifierErrorToTheClient(t *testing.T) {
	v := &fakeVerifier{err: errors.New(`token has invalid audience: want "billing", got "payments"`)}

	rec, _ := serveAuth(t, v, nil, privateRequest("Bearer abc.def.ghi"))

	if body := rec.Body.String(); strings.Contains(body, "billing") || strings.Contains(body, "audience") {
		t.Errorf("the 401 body repeats the parser's reason: %s\n"+
			"naming the failed claim lets a forged token be corrected one claim at a time", body)
	}
}

func TestAuthPassesAnAppErrorThroughWithItsOwnStatus(t *testing.T) {
	useCapture(t)

	v := &fakeVerifier{err: apperror.Unavailable("identity provider unavailable", errors.New("dial tcp: refused"))}

	rec, probe := serveAuth(t, v, nil, privateRequest("Bearer abc.def.ghi"))

	assertRejected(t, rec, probe, http.StatusServiceUnavailable, apperror.CodeUnavailable)
}

func TestAuthEnvelopeCarriesTheRequestID(t *testing.T) {
	v := &fakeVerifier{err: errors.New("token is expired")}

	rec, _ := serveAuth(t, v, nil, privateRequest("Bearer abc.def.ghi"))

	got, _ := errorBodyOf(t, rec)["request_id"].(string)
	if got == "" {
		t.Error("the 401 envelope has no request_id: the caller reporting a rejection has " +
			"nothing to quote, and the access log line cannot be found from it")
	}
	if header := rec.Header().Get(HeaderRequestID); got != header {
		t.Errorf("body request_id = %q, header = %q", got, header)
	}
}

func TestAuthSkipsTheExemptPath(t *testing.T) {
	v := &fakeVerifier{sub: "user-42"}
	skip := func(c *gin.Context) bool { return c.Request.URL.Path == "/" }

	rec, probe := serveAuth(t, v, skip, httptest.NewRequest(http.MethodGet, "/", nil))

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if !probe.reached {
		t.Error("the exempt route was not reached")
	}
	if v.calls != 0 {
		t.Errorf("Verify called %d times on an exempt path", v.calls)
	}
}

func TestAuthWithAnExactSkipStillGuardsEveryOtherPath(t *testing.T) {
	v := &fakeVerifier{sub: "user-42"}
	skip := func(c *gin.Context) bool { return c.Request.URL.Path == "/" }

	rec, probe := serveAuth(t, v, skip, privateRequest(""))

	assertRejected(t, rec, probe, http.StatusUnauthorized, apperror.CodeUnauthorized)
	if v.calls != 0 {
		t.Errorf("Verify called %d times", v.calls)
	}
}

func TestAuthWithANilSkipVerifiesEveryPath(t *testing.T) {
	v := &fakeVerifier{sub: "user-42"}

	rec, probe := serveAuth(t, v, nil, httptest.NewRequest(http.MethodGet, "/", nil))

	assertRejected(t, rec, probe, http.StatusUnauthorized, apperror.CodeUnauthorized)
}

func TestBearerParsing(t *testing.T) {
	cases := []struct {
		name   string
		header string
		want   string
		ok     bool
	}{
		{name: "empty header", header: "", want: "", ok: false},
		{name: "scheme only", header: "Bearer", want: "", ok: false},
		{name: "scheme and space", header: "Bearer ", want: "", ok: false},
		{name: "wrong scheme", header: "Basic abc", want: "", ok: false},
		{name: "token without a scheme", header: "abc.def.ghi", want: "", ok: false},
		{name: "canonical", header: "Bearer abc.def.ghi", want: "abc.def.ghi", ok: true},
		{name: "lowercase scheme", header: "bearer abc.def.ghi", want: "abc.def.ghi", ok: true},
		{name: "uppercase scheme", header: "BEARER abc.def.ghi", want: "abc.def.ghi", ok: true},
		{name: "padded token", header: "Bearer   abc.def.ghi  ", want: "abc.def.ghi", ok: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := bearer(tc.header)

			if ok != tc.ok {
				t.Errorf("ok = %v, want %v", ok, tc.ok)
			}
			if got != tc.want {
				t.Errorf("token = %q, want %q", got, tc.want)
			}
		})
	}
}
