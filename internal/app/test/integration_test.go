//go:build integration

package app_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	. "gin-boilerplate/internal/app"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/health"

	tcminio "github.com/testcontainers/testcontainers-go/modules/minio"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcrabbitmq "github.com/testcontainers/testcontainers-go/modules/rabbitmq"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
)

const (
	dbName   = "boilerplate"
	dbUser   = "app"
	dbPass   = "integration-only"
	minioKey = "minioadmin"
	minioSec = "minioadmin"
	bucket   = "boilerplate"

	brokerUser = "app"
	brokerPass = "integration-only"
	exchange   = "boilerplate"
	queue      = "boilerplate.integration"
)

// endpoints carries what the containers hand back. A positional list of seven
// strings is one transposition away from a test that fails for the wrong reason.
type endpoints struct {
	pgHost, pgPort string
	rdHost, rdPort string
	rbHost, rbPort string
	minio          string
}

var live config.Config

// rabbitReady replaces the module's own wait, which caps the broker's boot at 60 seconds. On a
// laptop with the other containers starting beside it, the Erlang VM alone can use most of that:
// one run hit the cap at 61 seconds with the ra systems still initialising. The log line waited
// for is unchanged; only the deadline moves. WithWaitStrategy would not do — it wraps the strategy
// in a ForAll with its own 60-second deadline, so both limits have to be raised together.
var rabbitReady = testcontainers.WithWaitStrategyAndDeadline(3*time.Minute,
	wait.ForLog(".*Server startup complete.*").AsRegexp().WithStartupTimeout(3*time.Minute))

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

	pg, err := tcpostgres.Run(ctx, "postgres:18",
		tcpostgres.WithDatabase(dbName),
		tcpostgres.WithUsername(dbUser),
		tcpostgres.WithPassword(dbPass),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		return fail(fmt.Errorf("postgres: %w", err))
	}
	terminators = append(terminators, terminate(pg))

	rd, err := tcredis.Run(ctx, "redis:8-alpine")
	if err != nil {
		return fail(fmt.Errorf("redis: %w", err))
	}
	terminators = append(terminators, terminate(rd))

	// Not minio/minio: Docker Hub answers an anonymous pull with 401, and the quay.io copy froze
	// at RELEASE.2025-09-07 when the upstream repository was archived. A laptop that pulled the
	// old image passes from its cache while an empty CI runner fails here before any test runs.
	// pgsty/minio is a maintained fork that keeps the same env, command, and health path, so
	// tcminio drives it unchanged; the tag is pinned because the fork publishes monthly.
	mn, err := tcminio.Run(ctx, "pgsty/minio:RELEASE.2026-08-04T00-00-00Z",
		tcminio.WithUsername(minioKey),
		tcminio.WithPassword(minioSec),
	)
	if err != nil {
		return fail(fmt.Errorf("minio: %w", err))
	}
	terminators = append(terminators, terminate(mn))

	rb, err := tcrabbitmq.Run(ctx, "rabbitmq:4.3.6-management-alpine",
		tcrabbitmq.WithAdminUsername(brokerUser),
		tcrabbitmq.WithAdminPassword(brokerPass),
		rabbitReady,
	)
	if err != nil {
		return fail(fmt.Errorf("rabbitmq: %w", err))
	}
	terminators = append(terminators, terminate(rb))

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
	rbHost, rbPort, err := hostPort(ctx, rb, "5672/tcp")
	if err != nil {
		return fail(err)
	}

	return baseConfig(endpoints{
		pgHost: pgHost, pgPort: pgPort,
		rdHost: rdHost, rdPort: rdPort,
		rbHost: rbHost, rbPort: rbPort,
		minio: mnHost + ":" + mnPort,
	}), stop, nil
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

func baseConfig(e endpoints) config.Config {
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
			Host: e.pgHost, Port: e.pgPort, Name: dbName, User: dbUser,
			Password: config.Secret(dbPass), SSLMode: "disable",
			MaxOpenConnections: 5, MaxIdleConnections: 2,
			ConnectionMaxLifeTime: time.Minute,
		},
		Redis: config.RedisConfig{
			Enabled: true,
			Host:    e.rdHost, Port: e.rdPort,
			DialTimeout:  0,
			ReadTimeout:  0,
			WriteTimeout: 0,
			PoolSize:     0,
		},
		RabbitMQ: config.RabbitConfig{
			Enabled: true,
			Host:    e.rbHost, Port: e.rbPort,
			User:               brokerUser,
			Password:           config.Secret(brokerPass),
			Vhost:              "/",
			Exchange:           exchange,
			Queue:              queue,
			Prefetch:           10,
			PublishTimeout:     5 * time.Second,
			ReconnectBaseDelay: 100 * time.Millisecond,
			ReconnectMaxDelay:  time.Second,
		},
		Minio: config.MinioConfig{
			Enabled:  true,
			Endpoint: e.minio, AccessKey: minioKey,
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

	want := map[string]bool{"postgres": false, "redis": false, "rabbitmq": false, "minio": false}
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

	wantOptional := map[string]bool{"postgres": false, "redis": true, "rabbitmq": true, "minio": true}
	for _, c := range report.Checks {
		if want, ok := wantOptional[c.Name]; ok && c.Optional != want {
			t.Errorf("%s: Optional = %v, want %v. Only postgres gates readiness: every route "+
				"needs it. An outage of an optional dependency that gates readiness pulls every "+
				"pod out of the Service at once, routes that never touch it included",
				c.Name, c.Optional, want)
		}
	}
}

func TestJWKSIsReportedAsOptional(t *testing.T) {
	ctx := context.Background()

	jwks, _ := startJWKS(t)

	cfg := live
	cfg.Auth = config.AuthConfig{
		Enabled:    true,
		JWKSURL:    jwks,
		Issuer:     testIssuer,
		Audience:   testAud,
		Algorithms: []string{"RS256"},
	}

	a, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = a.Shutdown(ctx) })

	report := a.Health().Ready(ctx)
	for _, c := range report.Checks {
		if c.Name != "jwks" {
			continue
		}
		if c.Status != health.StatusUp {
			t.Errorf("jwks = %q, want up", c.Status)
		}
		if !c.Optional {
			t.Errorf("jwks: Optional = false, want true. An identity provider outage would " +
				"pull every pod out of the Service at once")
		}

		return
	}
	t.Fatalf("jwks never reported with auth enabled (checks: %+v): buildModules stopped "+
		"registering the verifier's checker", report.Checks)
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
	if _, err := conns.Rabbit().Channel(); err == nil {
		t.Error("the RabbitMQ connection still opens channels after Shutdown: " +
			"its Close was registered but never ran")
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
