package profiling

import (
	"gin-boilerplate/internal/config"
	"runtime"
)

func Apply(cfg config.ProfilingConfig) {
	runtime.SetBlockProfileRate(cfg.BlockProfileRate)
	runtime.SetMutexProfileFraction(cfg.MutexProfileFraction)
}
