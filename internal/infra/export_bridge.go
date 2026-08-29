//go:build testbridge

package infra

import (
	"time"

	"gorm.io/gorm/logger"
)

var RedisTracingOptions = redisTracingOptions

func NewGormLogger(level logger.LogLevel, slowThreshold time.Duration) logger.Interface {
	return gormLogger{level: level, slowThreshold: slowThreshold}
}
