package metrics

func (m *Metrics) RateLimitDecision(result string) {
	m.rlDecisions.WithLabelValues(result).Inc()
}

func (m *Metrics) RateLimitDegraded(degraded bool) {
	if degraded {
		m.rlDegraded.Set(1)

		return
	}
	m.rlDegraded.Set(0)
}
