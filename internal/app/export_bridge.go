//go:build testbridge

package app

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/health"
	"gin-boilerplate/internal/http/router"
	"gin-boilerplate/internal/messaging"
	"gin-boilerplate/internal/metrics"
)

// Reaches the package internals from the out-of-package tests in ./test.
// The testbridge tag keeps this file out of every production build.

type (
	Connections = connections
	Modules     = modules
)

// ConnSpec and AppSpec carry the fields of structs whose members are unexported,
// which a caller outside the package cannot name in a composite literal. Leaving
// a field zero means the same thing it means in the struct itself: not wired.
type ConnSpec struct {
	Gorm   *gorm.DB
	SQL    *sql.DB
	Redis  *redis.Client
	Minio  *minio.Client
	Rabbit *messaging.Conn
}

func NewConnections(s ConnSpec) *connections {
	return &connections{gorm: s.Gorm, sql: s.SQL, redis: s.Redis, minio: s.Minio, rabbit: s.Rabbit}
}

func (c *connections) SQL() *sql.DB            { return c.sql }
func (c *connections) Redis() *redis.Client    { return c.redis }
func (c *connections) Minio() *minio.Client    { return c.minio }
func (c *connections) Rabbit() *messaging.Conn { return c.rabbit }

type AppSpec struct {
	Server     *http.Server
	Admin      *http.Server
	Closers    []func() error
	Health     *health.Service
	DrainDelay time.Duration
	Consumer   *messaging.Consumer
}

func NewApp(s AppSpec) *App {
	return &App{
		server:     s.Server,
		admin:      s.Admin,
		closers:    s.Closers,
		health:     s.Health,
		drainDelay: s.DrainDelay,
		consumer:   s.Consumer,
	}
}

func (a *App) Server() *http.Server             { return a.server }
func (a *App) Admin() *http.Server              { return a.admin }
func (a *App) Closers() []func() error          { return a.closers }
func (a *App) Health() *health.Service          { return a.health }
func (a *App) Listen(ctx context.Context) error { return a.listen(ctx) }

func (a *App) Connect(ctx context.Context, cfg config.Config) (*connections, error) {
	return a.connect(ctx, cfg)
}

func (a *App) BuildModules(c *connections, cfg config.Config, m *metrics.Metrics) (modules, error) {
	return a.buildModules(c, cfg, m)
}

func (a *App) CloseAll() error           { return a.closeAll() }
func (a *App) Drain(ctx context.Context) { a.drain(ctx) }

func NewServer(addr string, h http.Handler, cfg config.HttpConfig) *http.Server {
	return newServer(addr, h, cfg)
}

func (m modules) Admin() []router.Registrar       { return m.admin }
func (m modules) API() []router.Registrar         { return m.api }
func (m modules) Health() *health.Service         { return m.health }
func (m modules) Metrics() *metrics.Metrics       { return m.metrics }
func (m modules) Publisher() *messaging.Publisher { return m.publisher }
func (m modules) Consumer() *messaging.Consumer   { return m.consumer }

func NewConsumer(c *connections, handler map[string]messaging.Handler) *messaging.Consumer {
	return newConsumer(c, config.Config{}, metrics.New(), nil, handler)
}

func MergeHandler(sets ...map[string]messaging.Handler) map[string]messaging.Handler {
	return mergeHandlers(sets...)
}
