package app

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"gin-boilerplate/internal/health"

	"github.com/gin-gonic/gin"
)

// statusOf returns 0 when the server cannot be reached at all.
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

// Health moved to the admin listener, so the drain now depends on two servers
// shutting down in the right order. If the admin one goes first the kubelet
// stops seeing 503 and starts seeing a refused connection, which reads as a
// dead pod rather than one stepping aside, and the traffic in flight on the
// public listener is dropped instead of finished.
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

	a := &App{
		server:     public,
		admin:      admin,
		health:     svc,
		drainDelay: 500 * time.Millisecond,
	}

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

	// Caught mid-drain: the public listener has to be still serving, or the
	// drain delay is doing nothing for the requests it exists to protect.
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

// The whole point of draining: readiness has to start answering 503 while the
// server is still accepting and serving requests, so the load balancer can
// step aside before anything is actually torn down. Reverse the two and every
// rollout drops the requests that arrive in between.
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

	a := &App{server: server, health: svc, drainDelay: 500 * time.Millisecond}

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

	// Caught mid-drain: the server must still be serving, and liveness must
	// still be green or the kubelet would SIGKILL the pod right here.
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
