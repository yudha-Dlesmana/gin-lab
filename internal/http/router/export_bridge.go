//go:build testbridge

package router

import "github.com/gin-gonic/gin"

const (
	APIBasePath        = apiBasePath
	MaxMultipartMemory = maxMultipartMemory
)

func NewEngine(opts Options) (*gin.Engine, error) { return newEngine(opts) }

func PublicRoutes(base string, mods []Registrar) map[string]struct{} {
	return publicRoutes(base, mods)
}
