package metrics

func (m *Metrics) Published(result string) {
	m.published.WithLabelValues(result).Inc()
}

func (m *Metrics) Consumed(result string) {
	m.consumed.WithLabelValues(result).Inc()
}
