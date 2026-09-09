package metrics

type Feature string

const (
	FeatureRedis     Feature = "redis"
	FeatureRabbitMQ  Feature = "rabbitmq"
	FeatureMinio     Feature = "minio"
	FeatureAuth      Feature = "auth"
	FeatureRateLimit Feature = "ratelimit"
	FeatureTracing   Feature = "tracing"
)

var allFeatures = []Feature{
	FeatureRedis,
	FeatureRabbitMQ,
	FeatureMinio,
	FeatureAuth,
	FeatureRateLimit,
	FeatureTracing,
}

func (m *Metrics) SetFeatureEnabled(f Feature, enabled bool) {
	if enabled {
		m.features.WithLabelValues(string(f)).Set(1)

		return
	}
	m.features.WithLabelValues(string(f)).Set(0)
}
