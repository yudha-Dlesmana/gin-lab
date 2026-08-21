//go:build testbridge

package metrics

import "github.com/prometheus/client_golang/prometheus"

// Reaches the package internals from the out-of-package tests in ./test.
// The testbridge tag keeps this file out of every production build.

const Unmatched = unmatched

var AllFeatures = allFeatures

func (m *Metrics) Registry() *prometheus.Registry { return m.registry }
