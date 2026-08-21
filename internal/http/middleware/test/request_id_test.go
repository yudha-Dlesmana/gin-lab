package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"gin-boilerplate/internal/http/reqctx"

	"github.com/gin-gonic/gin"

	. "gin-boilerplate/internal/http/middleware"
)

func TestRequestIDGeneratesWhenAbsent(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var got string
	engine := gin.New()
	engine.Use(RequestID())
	engine.GET("/", func(c *gin.Context) {
		got = reqctx.RequestID(c.Request.Context())
	})

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if got == "" {
		t.Error("context carries no request ID")
	}
	if rec.Header().Get(HeaderRequestID) != got {
		t.Errorf("header = %q, context = %q", rec.Header().Get(HeaderRequestID), got)
	}
}

func TestRequestIDReusesInboundHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var got string
	engine := gin.New()
	engine.Use(RequestID())
	engine.GET("/", func(c *gin.Context) {
		got = reqctx.RequestID(c.Request.Context())
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(HeaderRequestID, "abc123")

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if got != "abc123" {
		t.Errorf("request ID = %q, want %q", got, "abc123")
	}
}

func TestRequestIDRejectsUnsafeInbound(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var got string
	engine := gin.New()
	engine.Use(RequestID())
	engine.GET("/", func(c *gin.Context) {
		got = reqctx.RequestID(c.Request.Context())
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(HeaderRequestID, "bad value!")

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if got == "bad value!" {
		t.Error("unsafe inbound ID was reused")
	}
	if got == "" {
		t.Error("no replacement ID was generated")
	}
}
