package response_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/http/reqctx"
	. "gin-boilerplate/internal/http/response"
)

func TestErrorUsesCodeStatusAndSnakeCaseKeys(t *testing.T) {
	c, rec := newContext(t)

	Error(c, apperror.NotFound("user not found"))

	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}

	obj := errorObject(t, rec)

	if obj["code"] != string(apperror.CodeNotFound) {
		t.Errorf("code = %v, want %q", obj["code"], apperror.CodeNotFound)
	}
	if obj["message"] != "user not found" {
		t.Errorf("message = %v, want %q", obj["message"], "user not found")
	}
}

func TestErrorOmitsEmptyDetailsAndRequestID(t *testing.T) {
	c, rec := newContext(t)

	Error(c, apperror.NotFound("user not found"))

	obj := errorObject(t, rec)

	if _, present := obj["details"]; present {
		t.Errorf("details must be omitted when nil: %s", rec.Body.String())
	}
	if _, present := obj["request_id"]; present {
		t.Errorf("request_id must be omitted when empty: %s", rec.Body.String())
	}
}

func TestErrorCarriesDetailsAndRequestID(t *testing.T) {
	c, rec := newContext(t)
	c.Request = c.Request.WithContext(
		reqctx.WithRequestID(c.Request.Context(), "abc123"),
	)

	fields := []apperror.FieldError{{Field: "email", Message: "email is required"}}
	Error(c, apperror.ValidationFields("request validation failed", fields))

	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusUnprocessableEntity)
	}

	obj := errorObject(t, rec)

	if obj["request_id"] != "abc123" {
		t.Errorf("request_id = %v, want %q", obj["request_id"], "abc123")
	}

	details, ok := obj["details"].([]any)
	if !ok || len(details) != 1 {
		t.Fatalf("details = %v, want one field error", obj["details"])
	}

	first, _ := details[0].(map[string]any)
	if first["field"] != "email" {
		t.Errorf("details[0].field = %v, want %q", first["field"], "email")
	}
}

func TestErrorHidesInternalCause(t *testing.T) {
	silenceLogs(t)

	c, rec := newContext(t)

	Error(c, errors.New(`pq: relation "users" does not exist`))

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}

	body := rec.Body.String()

	if strings.Contains(body, "relation") || strings.Contains(body, "pq:") {
		t.Errorf("internal cause leaked to client: %s", body)
	}

	message := errorObject(t, rec)["message"]
	if message != "internal server error" {
		t.Errorf("message = %v, want the fixed internal message", message)
	}
}

func TestErrorWithNilDoesNotPanic(t *testing.T) {
	silenceLogs(t)

	c, rec := newContext(t)

	Error(c, nil)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
}

func TestErrorAbortsHandlerChain(t *testing.T) {
	gin.SetMode(gin.TestMode)

	reached := false
	engine := gin.New()
	engine.GET("/",
		func(c *gin.Context) { Error(c, apperror.Forbidden("not allowed")) },
		func(c *gin.Context) { reached = true },
	)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if reached {
		t.Error("handler chain continued after Error")
	}
}
