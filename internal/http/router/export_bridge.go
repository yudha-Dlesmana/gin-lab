//go:build testbridge

package router

import "github.com/gin-gonic/gin"

// Reaches the package internals from the out-of-package tests in ./test.
// The testbridge tag keeps this file out of every production build.

const (
	APIBasePath        = apiBasePath
	MaxMultipartMemory = maxMultipartMemory
)

func NewEngine(opts Options) (*gin.Engine, error) { return newEngine(opts) }

func PublicRoutes(base string, mods []Registrar) map[string]struct{} {
	return publicRoutes(base, mods)
}
