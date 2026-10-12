package profiling

import (
	"net/http/pprof"

	"github.com/gin-gonic/gin"
)

var runtimeProfiles = []string{
	"allocs", "block", "goroutine", "goroutineleak", "heap", "mutex", "threadcreate",
}

func (h *Handler) Prefix() string { return "/debug/pprof" }

func (h *Handler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/", gin.WrapF(pprof.Index))
	g.GET("/cmdline", gin.WrapF(pprof.Cmdline))
	g.GET("/profile", gin.WrapF(pprof.Profile))
	g.GET("/symbol", gin.WrapF(pprof.Symbol))
	g.GET("/trace", gin.WrapF(pprof.Trace))

	for _, name := range runtimeProfiles {
		g.GET("/"+name, gin.WrapH(pprof.Handler(name)))
	}
}
