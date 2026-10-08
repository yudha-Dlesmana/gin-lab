package router

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"
	"gin-boilerplate/internal/http/middleware"
	"gin-boilerplate/internal/http/response"
	"gin-boilerplate/internal/metrics"

	_ "gin-boilerplate/docs"

	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
)

const apiBasePath = "/api/v1"
const maxMultipartMemory = 1 << 20

type Options struct {
	Config         config.AppConfig
	API            []Registrar
	Metrics        *metrics.Metrics
	Auth           middleware.Verifier
	RateLimit      *middleware.RateLimitOptions
	TrustedProxies []string
}

func New(opts Options, handlerTimeout time.Duration, maxBodyBytes int64) (http.Handler, error) {
	engine, err := newEngine(opts)
	if err != nil {
		return nil, err
	}
	return middleware.MaxBody(
		middleware.Timeout(engine, handlerTimeout),
		maxBodyBytes,
	), nil
}

func newEngine(opts Options) (*gin.Engine, error) {
	engine := gin.New()
	if err := engine.SetTrustedProxies(opts.TrustedProxies); err != nil {
		return nil, fmt.Errorf("trusted proxies: %w", err)
	}

	public := publicRoutes(apiBasePath, opts.API)
	limits := limitedRoutes(apiBasePath, opts.API)

	engine.MaxMultipartMemory = maxMultipartMemory
	mw := []gin.HandlerFunc{
		middleware.RequestID(),
		otelgin.Middleware(opts.Config.Name,
			otelgin.WithGinFilter(func(c *gin.Context) bool {
				return !strings.HasPrefix(c.Request.URL.Path, "/swagger")
			}),
		),
		middleware.Logger(),
	}
	if opts.Metrics != nil {
		mw = append(mw, opts.Metrics.Middleware())
	}
	mw = append(mw, middleware.Recovery())
	if opts.Auth != nil {
		var rec middleware.AuthRecorder
		if opts.Metrics != nil {
			rec = opts.Metrics
		}
		mw = append(mw, middleware.Auth(opts.Auth, skipAuth(public), rec))
	}
	if opts.RateLimit != nil {
		rl := *opts.RateLimit
		rl.PerRoute = limits
		mw = append(mw, middleware.RateLimit(rl))
	}

	engine.Use(mw...)

	seen := make(map[string]struct{})
	mount(engine.Group(apiBasePath), opts.API, seen)

	registered := registeredRoutes(engine)
	assertPublicRoutesExist(registered, public)
	assertLimitedRoutesExist(registered, limits)
	engine.NoRoute(func(gctx *gin.Context) {
		response.Error(gctx, apperror.NotFound("no route matches this path"))
	})

	if opts.Config.IsDevelopment() {
		engine.GET("/", func(ctx *gin.Context) {
			ctx.Redirect(http.StatusTemporaryRedirect, "/swagger/index.html")
		})
		engine.GET(
			"/swagger/*any",
			ginSwagger.WrapHandler(swaggerFiles.Handler),
		)
	}

	return engine, nil
}

func NewAdmin(mods []Registrar) *gin.Engine {
	engine := gin.New()
	_ = engine.SetTrustedProxies(nil)
	engine.Use(middleware.Recovery())

	mount(engine.Group("/"), mods, make(map[string]struct{}))
	return engine
}

func publicRoutes(base string, mods []Registrar) map[string]struct{} {
	out := make(map[string]struct{})
	for _, m := range mods {
		p, ok := m.(PublicRouter)
		if !ok {
			continue
		}
		for _, entry := range p.PublicRoutes() {
			method, path, found := strings.Cut(entry, " ")
			if !found {
				panic(fmt.Sprintf("router: %T declares %q with no method", m, entry))
			}
			out[method+" "+base+path] = struct{}{}
		}
	}
	return out
}
func limitedRoutes(base string, mods []Registrar) map[string]middleware.RouteLimit {
	out := make(map[string]middleware.RouteLimit)
	for _, m := range mods {
		l, ok := m.(LimitedRouter)
		if !ok {
			continue
		}
		for entry, limit := range l.LimitedRoutes() {
			method, path, found := strings.Cut(entry, " ")
			if !found {
				panic(fmt.Sprintf("router: %T limits %q with no method", m, entry))
			}
			if limit.Burst < 1 || limit.Period <= 0 {
				panic(fmt.Sprintf("router: %T limits %q with %+v: a zero burst rejects every"+" "+
					"request and a zero period limits none", m, entry, limit))
			}

			key := method + " " + base + path
			if _, dup := out[key]; dup {
				panic(fmt.Sprintf("router: %q is limited twice", key))
			}
			out[key] = limit
		}
	}
	return out
}

func skipAuth(public map[string]struct{}) func(c *gin.Context) bool {
	return func(c *gin.Context) bool {
		p := c.Request.URL.Path
		if p == "/" || strings.HasPrefix(p, "/swagger") {
			return true
		}

		_, ok := public[c.Request.Method+" "+c.FullPath()]

		return ok
	}
}

func registeredRoutes(engine *gin.Engine) map[string]struct{} {
	out := make(map[string]struct{})
	for _, r := range engine.Routes() {
		out[r.Method+" "+r.Path] = struct{}{}
	}
	return out
}

func assertPublicRoutesExist(registered, public map[string]struct{}) {
	for key := range public {
		if _, ok := registered[key]; !ok {
			panic(fmt.Sprintf("router: %q is declared public but no route matches it", key))
		}
	}
}
func assertLimitedRoutesExist(registered map[string]struct{}, limits map[string]middleware.RouteLimit) {
	for key := range limits {
		if _, ok := registered[key]; !ok {
			panic(fmt.Sprintf("router: %q carries a rate limit but no route matches it", key))
		}
	}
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
