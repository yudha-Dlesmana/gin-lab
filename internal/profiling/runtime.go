package profiling

import (
	"runtime"

	"gin-boilerplate/internal/config"
)

func Apply(cfg config.ProfilingConfig) {
	runtime.SetBlockProfileRate(cfg.BlockProfileRate)
	runtime.SetMutexProfileFraction(cfg.MutexProfileFraction)
}
