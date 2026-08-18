package metrics

func (m *Metrics) TraceExport(spans int, err error) {
	result := "ok"
	if err != nil {
		result = "error"
	}
	m.traceSpans.WithLabelValues(result).Add(float64(spans))
}
