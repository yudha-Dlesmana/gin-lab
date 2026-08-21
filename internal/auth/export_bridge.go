//go:build testbridge

package auth

import "time"

// Reaches the package internals from the out-of-package tests in ./test.
// The testbridge tag keeps this file out of every production build.

const Leeway time.Duration = leeway
