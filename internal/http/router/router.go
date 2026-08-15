package router

import (
	"fmt"
	_ "gin-boilerplate/docs"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/metrics"
	"net/http"
	"strings"
	"time"

	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"

	"github.com/gin-gonic/gin"
)

const apiBasePath = "/api/v1"
const maxMultipartMemory = 1 << 20

type Options struct {
	Config    config.AppConfig
	API       []Registrar
	Metrics   *metrics.Metrics
	Auth      middleware.Verifier
	RateLimit *middleware.RateLimitOptions
	Tracing   bool
}

func New(opts Options, handlerTimeout time.Duration, maxBodyBytes int64) http.Handler {
	return middleware.MaxBody(
		middleware.Timeout(newEngine(opts), handlerTimeout),
		maxBodyBytes,
	)
}

func newEngine(opts Options) *gin.Engine {
	engine := gin.New()
	_ = engine.SetTrustedProxies(nil)

	engine.MaxMultipartMemory = maxMultipartMemory
	mw := []gin.HandlerFunc{middleware.RequestID()}
	if opts.Tracing {
		mw = append(mw, otelgin.Middleware(opts.Config.Name,
			otelgin.WithGinFilter(func(c *gin.Context) bool {
				return !strings.HasPrefix(c.Request.URL.Path, "/swagger")
			}),
		))
	}
	mw = append(mw, middleware.Logger())
	if opts.Metrics != nil {
		mw = append(mw, opts.Metrics.Middleware())
	}
	mw = append(mw, middleware.Recovery())
	if opts.Auth != nil {
		mw = append(mw, middleware.Auth(opts.Auth, func(c *gin.Context) bool {
			p := c.Request.URL.Path

			return p == "/" || strings.HasPrefix(p, "/swagger")
		}))
	}
	if opts.RateLimit != nil {
		mw = append(mw, middleware.RateLimit(*opts.RateLimit))
	}

	engine.Use(mw...)

	seen := make(map[string]struct{})
	mount(engine.Group(apiBasePath), opts.API, seen)

	if opts.Config.IsDevelopment() {
		engine.GET("/", func(ctx *gin.Context) {
			ctx.Redirect(http.StatusTemporaryRedirect, "/swagger/index.html")
		})
		engine.GET(
			"/swagger/*any",
			ginSwagger.WrapHandler(swaggerFiles.Handler),
		)
	}

	return engine
}

func NewAdmin(mods []Registrar) *gin.Engine {
	engine := gin.New()
	_ = engine.SetTrustedProxies(nil)
	engine.Use(middleware.Recovery())

	mount(engine.Group("/"), mods, make(map[string]struct{}))
	return engine
}

func mount(parent *gin.RouterGroup, mods []Registrar, seen map[string]struct{}) {
	for _, m := range mods {
		g := parent.Group(m.Prefix())
		if _, dup := seen[g.BasePath()]; dup {
			panic(fmt.Sprintf("router: duplicate prefix %q from %T", g.BasePath(), m))
		}
		seen[g.BasePath()] = struct{}{}
		m.RegisterRoutes(g)
	}
}
