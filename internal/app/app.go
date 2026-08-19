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
	"gin-boilerplate/internal/messaging"
	"gin-boilerplate/internal/metrics"
	"gin-boilerplate/internal/tracing"

	"github.com/gin-gonic/gin"
)

type App struct {
	server     *http.Server
	admin      *http.Server
	closers    []func() error
	health     *health.Service
	drainDelay time.Duration
	consumer   *messaging.Consumer
}

func New(ctx context.Context, cfg config.Config) (*App, error) {
	a := &App{}

	gin.SetMode(cfg.App.GinMode())

	if err := bind.Setup(); err != nil {
		return nil, a.abort(fmt.Errorf("setup validation: %w", err))
	}

	metricSvc := metrics.New()

	shutdownTracing, err := tracing.Setup(ctx, cfg.Tracing, cfg.App, metricSvc)
	if err != nil {
		return nil, a.abort(fmt.Errorf("setup tracing: %w", err))
	}
	a.closers = append(a.closers, func() error {
		flushCtx, cancel := context.WithTimeout(context.Background(), cfg.Shutdown.Timeout)
		defer cancel()

		return shutdownTracing(flushCtx)
	})

	conns, err := a.connect(ctx, cfg)
	if err != nil {
		return nil, a.abort(err)
	}

	mod, err := a.buildModules(conns, cfg, metricSvc)
	if err != nil {
		return nil, a.abort(err)
	}
	a.health = mod.health
	a.consumer = mod.consumer
	a.drainDelay = cfg.Shutdown.DrainDelay

	handler, err := router.New(router.Options{
		Config:         cfg.App,
		API:            mod.api,
		Metrics:        mod.metrics,
		Auth:           mod.auth,
		RateLimit:      mod.ratelimit,
		TrustedProxies: cfg.Http.TrustedProxies,
		Tracing:        cfg.Tracing.Enabled,
	}, cfg.Http.HandlerTimeout, cfg.Http.MaxBodyBytes)
	if err != nil {
		return nil, a.abort(fmt.Errorf("setup router: %w", err))
	}

	adminHandler := router.NewAdmin(mod.admin)

	a.server = newServer(
		cfg.App.Addr(),
		handler,
		cfg.Http,
	)
	a.admin = newServer(
		cfg.App.AdminAddr(),
		adminHandler,
		cfg.Http,
	)

	return a, nil
}

func newServer(addr string, h http.Handler, cfg config.HttpConfig) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		MaxHeaderBytes:    cfg.MaxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelError),
	}
}

func serve(s *http.Server) error {
	if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (a *App) Run() error {
	errc := make(chan error, 2)
	if a.consumer != nil {
		a.consumer.Start(context.Background())
	}
	go func() { errc <- serve(a.admin) }()
	go func() { errc <- serve(a.server) }()
	return <-errc
}

func (a *App) drain(ctx context.Context) {
	a.health.Drain()
	if a.consumer != nil {
		if err := a.consumer.Stop(ctx); err != nil {
			slog.WarnContext(ctx, "consumer did not drain in time",
				slog.String("error", err.Error()))
		}
	}

	if a.drainDelay <= 0 {
		return
	}
	slog.Info("draining", slog.String("delay", a.drainDelay.String()))

	t := time.NewTimer(a.drainDelay)
	defer t.Stop()

	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

func (a *App) Shutdown(ctx context.Context) error {
	start := time.Now()
	a.drain(ctx)

	errs := []error{a.server.Shutdown(ctx)}

	if a.admin != nil {
		errs = append(errs, a.admin.Shutdown(ctx))
	}
	errs = append(errs, a.closeAll())

	if err := errors.Join(errs...); err != nil {
		return err
	}
	slog.Info("stopped", slog.String("took", time.Since(start).String()))

	return nil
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
