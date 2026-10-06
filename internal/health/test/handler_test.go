package health_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	. "gin-boilerplate/internal/health"
)

func newTestEngine(svc *Service) *gin.Engine {
	gin.SetMode(gin.TestMode)

	engine := gin.New()
	h := NewHandler(svc)
	h.RegisterRoutes(engine.Group(h.Prefix()))

	return engine
}

func do(t *testing.T, engine *gin.Engine, path string) (int, Report) {
	t.Helper()

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))

	var report Report
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return rec.Code, report
}

func TestReadyMapsStatusToHTTPCode(t *testing.T) {
	tests := []struct {
		name     string
		service  func() *Service
		wantCode int
		wantBody string
	}{
		{
			name:     "all checkers pass",
			service:  func() *Service { return NewService(&fakeChecker{name: "postgres"}) },
			wantCode: http.StatusOK,
			wantBody: StatusUp,
		},
		{
			name: "a checker fails",
			service: func() *Service {
				return NewService(&fakeChecker{name: "postgres", err: errors.New("down")})
			},
			wantCode: http.StatusServiceUnavailable,
			wantBody: StatusDown,
		},
		{
			name: "an optional checker fails",
			service: func() *Service {
				return NewService(
					&fakeChecker{name: "postgres"},
					Optional(&fakeChecker{name: "redis", err: errors.New("down")}),
				)
			},
			wantCode: http.StatusOK,
			wantBody: StatusUp,
		},
		{
			name: "draining",
			service: func() *Service {
				svc := NewService(&fakeChecker{name: "postgres"})
				svc.Drain()
				return svc
			},
			wantCode: http.StatusServiceUnavailable,
			wantBody: StatusDraining,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, report := do(t, newTestEngine(tt.service()), "/health/ready")

			if code != tt.wantCode {
				t.Errorf("status code = %d, want %d", code, tt.wantCode)
			}
			if report.Status != tt.wantBody {
				t.Errorf("body status = %q, want %q", report.Status, tt.wantBody)
			}
		})
	}
}

func TestLiveAnswersOKWhileDraining(t *testing.T) {
	svc := NewService(&fakeChecker{name: "postgres", err: errors.New("down")})
	svc.Drain()

	code, report := do(t, newTestEngine(svc), "/health/live")

	if code != http.StatusOK {
		t.Errorf("status code = %d, want %d", code, http.StatusOK)
	}
	if report.Status != StatusUp {
		t.Errorf("body status = %q, want %q", report.Status, StatusUp)
	}
}
