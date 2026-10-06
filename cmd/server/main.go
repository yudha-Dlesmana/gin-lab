package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"gin-boilerplate/internal/app"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/logging"
	"gin-boilerplate/migrations"
)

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
func main() {
	cfg, err := config.Load(version)
	if err != nil {
		fatal(err)
	}

	if err := logging.Setup(cfg.App); err != nil {
		fatal(err)
	}

	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		if err := runMigrate(cfg); err != nil {
			fatal(err)
		}

		return
	}

	if err := runServer(cfg); err != nil {
		fatal(err)
	}
}

func runServer(cfg config.Config) error {
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()

	startupCtx, cancel := context.WithTimeout(ctx, cfg.Startup.Timeout)
	defer cancel()

	a, err := app.New(startupCtx, cfg)
	if err != nil {
		return fmt.Errorf("init app: %w", err)
	}

	slog.Info("listening",
		slog.String("addr", cfg.App.Addr()),
		slog.String("admin_addr", cfg.App.AdminAddr()),
	)

	srvErr := make(chan error, 1)
	go func() {
		if err := a.Run(); err != nil {
			srvErr <- err
		}
	}()

	var runErr error
	select {
	case runErr = <-srvErr:
	case <-ctx.Done():
		slog.Info("shutting down")
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), cfg.Shutdown.Timeout)
	defer cancelShutdown()

	if err := a.Shutdown(shutdownCtx); err != nil {
		return errors.Join(runErr, fmt.Errorf("shutdown: %w", err))
	}

	return runErr
}

func runMigrate(cfg config.Config) error {
	res, err := migrations.Apply(migrations.FS, cfg.Postgres.MigrateDSN())
	if err != nil {
		return err
	}

	switch res.Outcome {
	case migrations.UpToDate:
		slog.Info("schema already up to date",
			slog.Uint64("schema_version", uint64(res.Version)))
	case migrations.SchemaAhead:
		slog.Warn("schema is newer than this binary, leaving it as is",
			slog.Uint64("schema_version", uint64(res.Version)),
			slog.Uint64("binary_latest", uint64(res.Latest)))
	default:
		slog.Info("schema migrated",
			slog.Uint64("schema_version", uint64(res.Version)))
	}

	return nil
}

func fatal(err error) {
	slog.Error("fatal", slog.String("error", err.Error()))
	os.Exit(1)
}
