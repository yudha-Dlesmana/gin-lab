package middleware_test

import (
	"gin-boilerplate/internal/apperror"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	. "gin-boilerplate/internal/http/middleware"
)

func TestRecoveryRendersEnvelopeAndHidesPanic(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := gin.New()
	engine.Use(Recovery(), RequestID())
	engine.GET("/", func(c *gin.Context) {
		panic("secret internal detail")
	})

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	id := rec.Header().Get(HeaderRequestID)
	if id == "" {
		t.Fatal("response carries no request ID")
	}

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}

	body := rec.Body.String()

	if strings.Contains(body, "secret internal detail") {
		t.Errorf("panic value leaked to client: %s", body)
	}
	if !strings.Contains(body, string(apperror.CodeInternal)) {
		t.Errorf("body is not the error envelope: %s", body)
	}
	if !strings.Contains(body, id) {
		t.Errorf("body does not carry the request ID: %s", body)
	}
}
