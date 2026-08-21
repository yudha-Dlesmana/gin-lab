//go:build testbridge

package infra

import (
	"time"

	"gorm.io/gorm/logger"
)

// Reaches the package internals from the out-of-package tests in ./test.
// The testbridge tag keeps this file out of every production build.

var RedisTracingOptions = redisTracingOptions

// TxKey returns the private context key the pool uses to carry a transaction.
// Handing out the value keeps the type itself unexported, which is the property
// the tests are there to pin down.
func TxKey() any { return txKey{} }

func NewGormLogger(level logger.LogLevel, slowThreshold time.Duration) logger.Interface {
	return gormLogger{level: level, slowThreshold: slowThreshold}
}
