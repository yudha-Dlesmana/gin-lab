package metrics

func (m *Metrics) Published(result string) {
	m.published.WithLabelValues(result).Inc()
}
