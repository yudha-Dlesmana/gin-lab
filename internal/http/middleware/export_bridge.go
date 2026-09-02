//go:build testbridge

package middleware

import "time"

// Reaches the package internals from the out-of-package tests in ./test.
// The testbridge tag keeps this file out of every production build.

const (
	ResultAllow    = resultAllow
	ResultDeny     = resultDeny
	ResultError    = resultError
	ResultCanceled = resultCanceled
	ResultSkipped  = resultSkipped
)

func Bearer(header string) (string, bool) { return bearer(header) }

func CeilSeconds(d time.Duration) int { return ceilSeconds(d) }
