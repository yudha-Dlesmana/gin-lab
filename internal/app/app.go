package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/health"
	"gin-boilerplate/internal/http/bind"
	"gin-boilerplate/internal/http/router"

	"github.com/gin-gonic/gin"
)

type App struct {
	server     *http.Server
	closers    []func() error
	health     *health.Service
	drainDelay time.Duration
}

func New(ctx context.Context, cfg config.Config) (*App, error) {
	a := &App{}

	gin.SetMode(cfg.App.GinMode())

	if err := bind.Setup(); err != nil {
		return nil, a.abort(fmt.Errorf("setup validation: %w", err))
	}

	conns, err := a.connect(ctx, cfg)
	if err != nil {
		return nil, a.abort(err)
	}

	mod := buildModules(conns, cfg)
	a.health = mod.health
	a.drainDelay = cfg.Shutdown.DrainDelay

	engine := router.New(router.Options{
		Config: cfg.App,
		System: mod.system,
		API:    mod.api,
	})

	a.server = &http.Server{
		Addr:              cfg.App.Addr(),
		Handler:           engine,
		ReadHeaderTimeout: cfg.Http.ReadHeaderTimeout,
		ReadTimeout:       cfg.Http.ReadTimeout,
		WriteTimeout:      cfg.Http.WriteTimeout,
		IdleTimeout:       cfg.Http.IdleTimeout,
		MaxHeaderBytes:    cfg.Http.MaxHeaderBytes,
	}

	return a, nil
}

func (a *App) Run() error {
	return a.server.ListenAndServe()
}

func (a *App) drain(ctx context.Context) {
	a.health.Drain()

	if a.drainDelay <= 0 {
		return
	}
	slog.Info("draining", slog.Duration("delay", a.drainDelay))

	t := time.NewTimer(a.drainDelay)
	defer t.Stop()

	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

func (a *App) Shutdown(ctx context.Context) error {
	a.drain(ctx)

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
	var errs []error
	for _, v := range slices.Backward(a.closers) {
		if cerr := v(); cerr != nil {
			errs = append(errs, cerr)
		}
	}
	a.closers = nil

	return errors.Join(errs...)
}
