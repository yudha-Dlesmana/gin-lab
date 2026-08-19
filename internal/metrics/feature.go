package metrics

type Feature string

const (
	FeatureAuth      Feature = "auth"
	FeatureRateLimit Feature = "ratelimit"
	FeatureTracing   Feature = "tracing"
	FeatureRabbitMQ  Feature = "rabbitmq"
)

var allFeatures = []Feature{FeatureAuth, FeatureRateLimit, FeatureTracing, FeatureRabbitMQ}

func (m *Metrics) SetFeatureEnabled(f Feature, enabled bool) {
	if enabled {
		m.features.WithLabelValues(string(f)).Set(1)

		return
	}
	m.features.WithLabelValues(string(f)).Set(0)
}
