//go:build testbridge

package apperror

// Reaches the package internals from the out-of-package tests in ./test.
// The testbridge tag keeps this file out of every production build.

var HTTPStatus = httpStatus
