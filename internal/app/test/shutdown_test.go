package app_test

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"gin-boilerplate/internal/health"

	"github.com/gin-gonic/gin"

	. "gin-boilerplate/internal/app"
)

func statusOf(client *http.Client, url string) int {
	res, err := client.Get(url)
	if err != nil {
		return 0
	}
	defer res.Body.Close()

	return res.StatusCode
}

func listen(t *testing.T, h http.Handler) (*http.Server, string) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := &http.Server{Handler: h}
	go func() { _ = server.Serve(ln) }()

	return server, "http://" + ln.Addr().String()
}

func TestShutdownKeepsAdminAliveWhileThePublicListenerDrains(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := health.NewService()
	adminEngine := gin.New()
	health.NewHandler(svc).RegisterRoutes(adminEngine.Group("/health"))

	publicEngine := gin.New()
	publicEngine.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })

	admin, adminURL := listen(t, adminEngine)
	public, publicURL := listen(t, publicEngine)

	client := &http.Client{
		Timeout:   time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}
	ready := adminURL + "/health/ready"
	ping := publicURL + "/ping"

	if code := statusOf(client, ready); code != http.StatusOK {
		t.Fatalf("before shutdown: ready = %d, want %d", code, http.StatusOK)
	}

	a := NewApp(AppSpec{
		Server:     public,
		Admin:      admin,
		Health:     svc,
		DrainDelay: 500 * time.Millisecond,
	})

	done := make(chan error, 1)
	go func() { done <- a.Shutdown(context.Background()) }()

	var drained bool
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		if statusOf(client, ready) == http.StatusServiceUnavailable {
			drained = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !drained {
		t.Fatal("readiness never reported 503 on the admin listener")
	}

	if code := statusOf(client, ping); code != http.StatusOK {
		t.Errorf("during drain: public ping = %d, want %d", code, http.StatusOK)
	}

	if err := <-done; err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if code := statusOf(client, ping); code != 0 {
		t.Errorf("after shutdown: public ping = %d, want the listener to be closed", code)
	}
	if code := statusOf(client, ready); code != 0 {
		t.Errorf("after shutdown: ready = %d, want the listener to be closed", code)
	}
}

func TestShutdownStopsRoutingBeforeItStopsServing(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := health.NewService()
	h := health.NewHandler(svc)
	engine := gin.New()
	h.RegisterRoutes(engine.Group(h.Prefix()))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := &http.Server{Handler: engine}
	go func() { _ = server.Serve(ln) }()

	ready := "http://" + ln.Addr().String() + "/health/ready"
	live := "http://" + ln.Addr().String() + "/health/live"
	client := &http.Client{
		Timeout:   time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}

	if code := statusOf(client, ready); code != http.StatusOK {
		t.Fatalf("before shutdown: ready = %d, want %d", code, http.StatusOK)
	}

	a := NewApp(AppSpec{Server: server, Health: svc, DrainDelay: 500 * time.Millisecond})

	done := make(chan error, 1)
	go func() { done <- a.Shutdown(context.Background()) }()

	var drained bool
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		if statusOf(client, ready) == http.StatusServiceUnavailable {
			drained = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !drained {
		t.Fatal("readiness never reported 503 before the server stopped")
	}

	if code := statusOf(client, live); code != http.StatusOK {
		t.Errorf("during drain: live = %d, want %d", code, http.StatusOK)
	}

	if err := <-done; err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if code := statusOf(client, ready); code != 0 {
		t.Errorf("after shutdown: ready = %d, want the listener to be closed", code)
	}
}
