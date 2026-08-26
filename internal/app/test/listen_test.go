package app_test

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"gin-boilerplate/internal/health"

	. "gin-boilerplate/internal/app"
)

// freePort reserves a port and hands it back released, which is the only way to
// name a port that is free right now without hardcoding one.
func freePort(t *testing.T) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a port: %v", err)
	}
	addr := ln.Addr().String()

	if err := ln.Close(); err != nil {
		t.Fatalf("release the reserved port: %v", err)
	}

	return addr
}

func mustBeFree(t *testing.T, addr, what string) {
	t.Helper()

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("%s is still held: %v", what, err)
	}
	_ = ln.Close()
}

// The public listener is opened first. If the admin one then fails, nothing is
// left holding the public port — otherwise a boot that failed on the admin port
// would make the next attempt fail on the public one instead, pointing at the
// wrong problem.
func TestListenReleasesThePublicPortWhenTheAdminPortIsTaken(t *testing.T) {
	publicAddr := freePort(t)
	adminAddr := freePort(t)

	blocker, err := net.Listen("tcp", adminAddr)
	if err != nil {
		t.Fatalf("occupy the admin port: %v", err)
	}
	defer func() { _ = blocker.Close() }()

	a := NewApp(AppSpec{
		Server: &http.Server{Addr: publicAddr},
		Admin:  &http.Server{Addr: adminAddr},
	})

	if err := a.Listen(context.Background()); err == nil {
		t.Fatal("Listen succeeded even though the admin port was taken")
	}

	mustBeFree(t, publicAddr, "the public port after a failed Listen")
}

// Listen registers both listeners as closers, so a boot that fails after them
// releases the ports. Without this, App.New returning an error would leave the
// ports held until the process died.
func TestClosersReleaseBothListeners(t *testing.T) {
	publicAddr := freePort(t)
	adminAddr := freePort(t)

	a := NewApp(AppSpec{
		Server: &http.Server{Addr: publicAddr},
		Admin:  &http.Server{Addr: adminAddr},
	})

	if err := a.Listen(context.Background()); err != nil {
		t.Fatalf("Listen: %v", err)
	}

	if err := a.CloseAll(); err != nil {
		t.Fatalf("CloseAll: %v", err)
	}

	mustBeFree(t, publicAddr, "the public port after CloseAll")
	mustBeFree(t, adminAddr, "the admin port after CloseAll")
}

// Shutdown closes the listeners through the servers, then closeAll closes them a
// second time. That second Close always fails, and if its error were reported a
// perfectly clean stop would come back as an error and exit the process with 1.
func TestShutdownStaysCleanEvenThoughTheListenersAreClosedTwice(t *testing.T) {
	publicAddr := freePort(t)
	adminAddr := freePort(t)

	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	a := NewApp(AppSpec{
		Server: &http.Server{Addr: publicAddr, Handler: mux},
		Admin:  &http.Server{Addr: adminAddr, Handler: mux},
		Health: health.NewService(),
	})

	if err := a.Listen(context.Background()); err != nil {
		t.Fatalf("Listen: %v", err)
	}

	served := make(chan error, 1)
	go func() { served <- a.Run() }()

	// Prove Serve actually took the listener, so the double close below is the
	// real thing rather than a shutdown that raced ahead of it.
	res, err := http.Get("http://" + publicAddr + "/ping")
	if err != nil {
		t.Fatalf("the public listener is not serving: %v", err)
	}
	_ = res.Body.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := a.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown reported an error on a clean stop: %v", err)
	}

	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("Run returned an error on a clean stop: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after Shutdown")
	}

	mustBeFree(t, publicAddr, "the public port after Shutdown")
	mustBeFree(t, adminAddr, "the admin port after Shutdown")
}
