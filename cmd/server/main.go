package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"log/slog"
	"os/signal"

	"gin-boilerplate/internal/app"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/logging"
	"gin-boilerplate/migrations"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

// version is the build currently running. It is attached to every log line
// and every trace so an error can be tied back to the release that produced
// it.
// It becomes AppConfig.Version, which is required, hence the "dev" default.
// Image builds override it through -ldflags "-X main.version=...".
var version = "dev"

// @title						Gin Boilerplate API
// @version						0.1
// @description					Starting point for a new service.
// @host						localhost:4041
// @BasePath					/
// @securityDefinitions.apikey	BearerAuth
// @in							header
// @name						Authorization
// @description					JWT bearer token. Paste "Bearer <token>".

// main runs the service. Failures from either the server or the migrations are
// reported here as a single log line, then the process exits non-zero. os.Exit
// is called only here because it bypasses every defer; cleanup therefore lives
// in run and runMigrate.
func main() {
	// deploy/deployment.yaml pass "migrate" to apply pending migration before
	// the server start, and is meant to be the only caller.
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		if err := runMigrate(); err != nil {
			slog.Error("fatal", slog.String("error", err.Error()))
			os.Exit(1)
		}

		return
	}

	if err := runServer(); err != nil {
		slog.Error("fatal", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func runServer() error {
	cfg, err := config.Load(version)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	err = setupLogger(cfg.App)
	if err != nil {
		return fmt.Errorf("setup logger: %w", err)
	}

	startupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	a, err := app.New(startupCtx, cfg)
	if err != nil {
		return fmt.Errorf("init app: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()

	srvErr := make(chan error, 1)
	go func() {
		if err := a.Run(); err != nil {
			srvErr <- err
		}
	}()

	slog.Info("listening",
		slog.String("addr", cfg.App.Addr()),
		slog.String("admin_addr", cfg.App.AdminAddr()),
	)

	var runErr error
	select {
	case runErr = <-srvErr:
	case <-ctx.Done():
		slog.Info("shutting down")
	}
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), cfg.Shutdown.Timeout)
	defer cancelShutdown()

	if err := a.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}

	return runErr
}

func runMigrate() error {
	cfg, err := config.Load(version)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	err = setupLogger(cfg.App)
	if err != nil {
		return fmt.Errorf("setup logger: %w", err)
	}

	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return fmt.Errorf("open migrations: %w", err)
	}
	defer func() { _ = src.Close() }()

	dsn := "pgx5://" + strings.TrimPrefix(cfg.Postgres.DSN(), "postgres://")

	m, err := migrate.NewWithSourceInstance("iofs", src, dsn)
	if err != nil {
		return fmt.Errorf("open migrator: %w", err)
	}
	defer func() { _, _ = m.Close() }()

	switch err := m.Up(); {
	case err == nil:
	case errors.Is(err, migrate.ErrNoChange):
		slog.Info("schema already up to date")
		return nil
	default:
		return fmt.Errorf("apply migrations: %w", err)
	}

	applied, dirty, err := m.Version()
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}

	slog.Info("schema migrated",
		slog.Uint64("schema_version", uint64(applied)),
		slog.Bool("dirty", dirty),
	)

	return nil
}

func setupLogger(cfg config.AppConfig) error {
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		return err
	}

	opts := &slog.HandlerOptions{Level: level}

	var handler slog.Handler
	if cfg.IsDevelopment() {
		handler = slog.NewTextHandler(os.Stdout, opts)
	} else {
		handler = slog.NewJSONHandler(os.Stdout, opts)
	}

	slog.SetDefault(slog.New(logging.New(handler)).With(
		slog.String("service", cfg.Name),
		slog.String("version", cfg.Version),
	))

	return nil
}
