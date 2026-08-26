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
//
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
// in runServer and runMigrate.
func main() {
	// deploy/deployment.yaml passes "migrate" to apply pending migrations before
	// the server starts, and is meant to be the only caller.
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

// runServer owns the whole service lifecycle, from nothing to a clean stop:
// set up, start, wait, tear down. It returns nil when a signal stopped it,
// otherwise the error that did.
func runServer() error {
	// Phase 1 — prepare: build everything the service needs. A failure here
	// returns before anything is listening.
	cfg, err := config.Load(version)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	// Comes before the rest of startup, which then logs in the configured format.
	err = setupLogger(cfg.App)
	if err != nil {
		return fmt.Errorf("setup logger: %w", err)
	}

	// Bounds the dependency dials instead of letting a hung one hold the
	// container half-started forever.
	startupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	a, err := app.New(startupCtx, cfg)
	if err != nil {
		return fmt.Errorf("init app: %w", err)
	}

	// Phase 2 — arm the two ways this can stop: a signal from outside, a failed
	// server from inside.

	// Turns an OS signal into a cancelled context.
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Carries the error if a server stops on its own, buffered so the goroutine
	// can always exit.
	srvErr := make(chan error, 1)

	// Starts both HTTP servers. a.Run blocks, so it runs here rather than
	// stopping runServer at this line.
	go func() {
		if err := a.Run(); err != nil {
			srvErr <- err
		}
	}()

	slog.Info("listening",
		slog.String("addr", cfg.App.Addr()),
		slog.String("admin_addr", cfg.App.AdminAddr()),
	)

	// Phase 3 — wait for whichever comes first. runErr ends up set only when a
	// server failed, which is what makes the exit code 1.
	var runErr error
	select {
	case runErr = <-srvErr:
	case <-ctx.Done():
		slog.Info("shutting down")
	}

	// Phase 4 — tear down. Both paths reach this, so nothing exits with
	// connections still open.

	// Deliberately not derived from ctx: ctx is already cancelled by the signal
	// that got us here, and shutdown needs a live deadline of its own.
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), cfg.Shutdown.Timeout)
	defer cancelShutdown()

	if err := a.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}

	return runErr
}

// runMigrate brings the schema up to date, then returns: prepare, open, apply,
// report. It returns nil when the migrations applied cleanly or the schema
// was already current, otherwise the error that stopped it.
func runMigrate() error {
	// Phase 1 — prepare: the same config and logger the server uses, so the two
	// can never disagree about which database this is.
	cfg, err := config.Load(version)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	err = setupLogger(cfg.App)
	if err != nil {
		return fmt.Errorf("setup logger: %w", err)
	}

	// Phase 2 — open the migration source and the database.

	// The files come from the binary, not from disk, so the schema a build knows
	// about always ships with it.
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return fmt.Errorf("open migrations: %w", err)
	}
	defer func() { _ = src.Close() }()

	// golang-migrate picks its driver from the URL scheme; pgx5 points it at the
	// same driver the app uses.
	dsn := "pgx5://" + strings.TrimPrefix(cfg.Postgres.DSN(), "postgres://")

	m, err := migrate.NewWithSourceInstance("iofs", src, dsn)
	if err != nil {
		return fmt.Errorf("open migrator: %w", err)
	}
	defer func() { _, _ = m.Close() }()

	// Phase 3 — apply. ErrNoChange has to count as success: this runs once per
	// pod, so every pod after the first finds nothing left to do.
	switch err := m.Up(); {
	case err == nil:
	case errors.Is(err, migrate.ErrNoChange):
		slog.Info("schema already up to date")
		return nil
	default:
		return fmt.Errorf("apply migrations: %w", err)
	}

	// Phase 4 — report. dirty means an earlier run died mid-migration; the next
	// one will refuse to start until someone forces the version by hand.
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

// setupLogger configures the one slog logger the whole service writes through:
// parse the level, pick the format, install it. It fails only on an
// unrecognised cfg.LogLevel.
func setupLogger(cfg config.AppConfig) error {
	// Phase 1 — parse. An invalid LOG_LEVEL is caught here, not by the config
	// validator, so it surfaces at boot instead of at load.
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		return err
	}

	opts := &slog.HandlerOptions{Level: level}

	// Phase 2 — pick the format: readable while developing, machine-readable
	// everywhere else.
	var handler slog.Handler
	if cfg.IsDevelopment() {
		handler = slog.NewTextHandler(os.Stdout, opts)
	} else {
		handler = slog.NewJSONHandler(os.Stdout, opts)
	}

	// Phase 3 — install. logging.New pulls request_id and trace_id off the
	// context, but only for calls that pass one.
	slog.SetDefault(slog.New(logging.New(handler)).With(
		slog.String("service", cfg.Name),
		slog.String("version", cfg.Version),
	))

	return nil
}
