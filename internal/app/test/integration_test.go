//go:build integration

package app_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/health"

	"github.com/testcontainers/testcontainers-go"
	tcminio "github.com/testcontainers/testcontainers-go/modules/minio"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	. "gin-boilerplate/internal/app"
)

const (
	dbName   = "boilerplate"
	dbUser   = "app"
	dbPass   = "integration-only"
	minioKey = "minioadmin"
	minioSec = "minioadmin"
	bucket   = "boilerplate"
)

var live config.Config

func TestMain(m *testing.M) {
	ctx := context.Background()

	cfg, stop, err := startDependencies(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "start dependencies: %v\n", err)
		os.Exit(1)
	}
	live = cfg

	code := m.Run()
	stop()
	os.Exit(code)
}

func startDependencies(ctx context.Context) (config.Config, func(), error) {
	var terminators []func()
	stop := func() {
		for _, t := range terminators {
			t()
		}
	}
	fail := func(err error) (config.Config, func(), error) {
		stop()
		return config.Config{}, func() {}, err
	}

	pg, err := tcpostgres.Run(ctx, "postgres:18-alpine",
		tcpostgres.WithDatabase(dbName),
		tcpostgres.WithUsername(dbUser),
		tcpostgres.WithPassword(dbPass),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		return fail(fmt.Errorf("postgres: %w", err))
	}
	terminators = append(terminators, terminate(pg))

	rd, err := tcredis.Run(ctx, "redis:7-alpine")
	if err != nil {
		return fail(fmt.Errorf("redis: %w", err))
	}
	terminators = append(terminators, terminate(rd))

	mn, err := tcminio.Run(ctx, "minio/minio:latest",
		tcminio.WithUsername(minioKey),
		tcminio.WithPassword(minioSec),
	)
	if err != nil {
		return fail(fmt.Errorf("minio: %w", err))
	}
	terminators = append(terminators, terminate(mn))

	pgHost, pgPort, err := hostPort(ctx, pg, "5432/tcp")
	if err != nil {
		return fail(err)
	}
	rdHost, rdPort, err := hostPort(ctx, rd, "6379/tcp")
	if err != nil {
		return fail(err)
	}
	mnHost, mnPort, err := hostPort(ctx, mn, "9000/tcp")
	if err != nil {
		return fail(err)
	}

	return baseConfig(pgHost, pgPort, rdHost, rdPort, mnHost+":"+mnPort), stop, nil
}

func terminate(c testcontainers.Container) func() {
	return func() {
		if err := testcontainers.TerminateContainer(c); err != nil {
			fmt.Fprintf(os.Stderr, "terminate container: %v\n", err)
		}
	}
}

func hostPort(ctx context.Context, c testcontainers.Container, port string) (string, string, error) {
	host, err := c.Host(ctx)
	if err != nil {
		return "", "", err
	}
	mapped, err := c.MappedPort(ctx, port)
	if err != nil {
		return "", "", err
	}

	return host, mapped.Port(), nil
}

func baseConfig(pgHost, pgPort, rdHost, rdPort, minioEndpoint string) config.Config {
	return config.Config{
		App: config.AppConfig{
			Name: "gin-boilerplate", Version: "integration",
			Env: "production", Port: "4000", AdminPort: "4001",
		},
		Http: config.HttpConfig{
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      20 * time.Second,
			HandlerTimeout:    18 * time.Second,
			IdleTimeout:       60 * time.Second,
			MaxHeaderBytes:    1 << 20,
			MaxBodyBytes:      8 << 20,
		},
		Outbound: config.OutboundConfig{
			Timeout: 5 * time.Second, MaxAttempts: 1,
			RetryBaseDelay:  100 * time.Millisecond,
			BreakerFailures: 5, BreakerReset: 30 * time.Second,
		},
		Shutdown: config.ShutdownConfig{DrainDelay: 0, Timeout: 10 * time.Second},
		Tracing:  config.TracingConfig{Endpoint: "http://127.0.0.1:4318", SampleRatio: 1},
		Postgres: config.PostgresConfig{
			Host: pgHost, Port: pgPort, Name: dbName, User: dbUser,
			Password: config.Secret(dbPass), SSLMode: "disable",
			MaxOpenConnections: 5, MaxIdleConnections: 2,
			ConnectionMaxLifeTime: time.Minute,
		},
		Redis: config.RedisConfig{
			Enabled: true,
			Host:    rdHost, Port: rdPort,
			DialTimeout:  0,
			ReadTimeout:  0,
			WriteTimeout: 0,
			PoolSize:     0,
		},
		Minio: config.MinioConfig{
			Enabled:  true,
			Endpoint: minioEndpoint, AccessKey: minioKey,
			SecretKey: config.Secret(minioSec), Bucket: bucket, UseSSL: "false",
		},
	}
}

func TestNewReachesEveryDependency(t *testing.T) {
	ctx := context.Background()

	a, err := New(ctx, live)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = a.Shutdown(ctx) })

	report := a.Health().Ready(ctx)
	if report.Status != health.StatusUp {
		t.Errorf("status = %q, want %q (checks: %+v)", report.Status, health.StatusUp, report.Checks)
	}

	want := map[string]bool{"postgres": false, "redis": false, "minio": false}
	for _, c := range report.Checks {
		want[c.Name] = true
		if c.Status != health.StatusUp {
			t.Errorf("%s = %q, want up", c.Name, c.Status)
		}
	}
	for name, seen := range want {
		if !seen {
			t.Errorf("%s never reported: buildModules stopped registering its checker, "+
				"and readiness now answers up while that dependency is unwatched", name)
		}
	}
}

func TestShutdownReleasesEveryConnection(t *testing.T) {
	ctx := context.Background()

	a, err := New(ctx, live)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// A second set of handles, registered on the same closer list, so their
	// state after Shutdown is observable from here.
	conns, err := a.Connect(ctx, live)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}

	if err := a.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	if err := conns.SQL().PingContext(ctx); err == nil {
		t.Error("the Postgres pool still answers after Shutdown: its Close was registered but never ran")
	}
	if err := conns.Redis().Ping(ctx).Err(); err == nil {
		t.Error("the Redis client still answers after Shutdown: its Close was registered but never ran")
	}
}

func TestNewClosesWhatItOpenedWhenItFails(t *testing.T) {
	ctx := context.Background()

	broken := live
	broken.Minio.Endpoint = "127.0.0.1:1"

	a, err := New(ctx, broken)
	if err == nil {
		t.Fatal("New succeeded with an unreachable MinIO, want an error")
	}
	if a != nil {
		t.Errorf("New returned %v alongside an error, want nil", a)
	}
}
