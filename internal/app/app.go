package app

import (
	"context"
	"fmt"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/router"
	"gin-boilerplate/internal/validation"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

type App struct {
	server  *http.Server
	closers []func() error
}

func New(ctx context.Context, cfg config.Config) (*App, error) {
	a := &App{}

	gin.SetMode(cfg.App.GinMode())

	if err := validation.Setup(); err != nil {
		return nil, a.abort(fmt.Errorf("setup validation: %w", err))
	}

	conns, err := a.connect(ctx, cfg)
	if err != nil {
		return nil, a.abort(err)
	}

	h := buildHandlers(conns, cfg)

	engine := router.New(router.Options{
		Config: cfg.App,
		System: []router.Registrar{h.health},
	})

	a.server = &http.Server{
		Addr:              cfg.App.Addr(),
		Handler:           engine,
		ReadHeaderTimeout: 5 * time.Second,
	}

	return a, nil
}

func (a *App) Run() error {
	return a.server.ListenAndServe()
}

func (a *App) Shutdown(ctx context.Context) error {
	if err := a.server.Shutdown(ctx); err != nil {
		return err
	}
	return a.closeAll()
}

func (a *App) abort(err error) error {
	_ = a.closeAll()
	return err
}

func (a *App) closeAll() error {
	var firstErr error
	for i := len(a.closers) - 1; i >= 0; i-- {
		if cerr := a.closers[i](); cerr != nil && firstErr == nil {
			firstErr = cerr
		}
	}
	a.closers = nil
	return firstErr
}
