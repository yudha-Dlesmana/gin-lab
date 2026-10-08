package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

const unmatched = "unmatched"

type Metrics struct {
	registry       *prometheus.Registry
	duration       *prometheus.HistogramVec
	inFlight       prometheus.Gauge
	rlDecisions    *prometheus.CounterVec
	rlDegraded     prometheus.Gauge
	traceSpans     *prometheus.CounterVec
	traceRecorded  prometheus.Counter
	features       *prometheus.GaugeVec
	published      *prometheus.CounterVec
	consumed       *prometheus.CounterVec
	authRejections *prometheus.CounterVec
}

func New() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		duration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "http_request_duration_seconds",
				Help:    "Latency of HTTP requests served by the public engine.",
				Buckets: prometheus.DefBuckets,
			},
			[]string{"method", "path", "status"},
		),
		inFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "http_requests_in_flight",
			Help: "Number of HTTP requests currently being served.",
		}),
		rlDecisions: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "ratelimit_decisions_total",
				Help: "Rate limiter decisions by outcome.",
			},
			[]string{"result"},
		),
		rlDegraded: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "ratelimit_degraded",
			Help: "1 when the rate limiter is failing open, 0 otherwise",
		}),
		traceSpans: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "tracing_spans_exported_total",
				Help: "Spans handed to the OTLP exporter by outcome",
			},
			[]string{"result"},
		),
		traceRecorded: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "tracing_span_recorded_total",
			Help: "Spans the SDK finished recording, before the exporter.",
		}),
		features: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Name: "app_feature_enabled",
				Help: "1 when an optional feature is wired into the engine, 0 when it is off",
			},
			[]string{"feature"},
		),
		published: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "messaging_published_total",
				Help: "Messages handed to the broker by outcome.",
			},
			[]string{"result"},
		),
		consumed: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "messaging_consumed_total",
				Help: "Messages received from the broker by outcome.",
			},
			[]string{"result"},
		),
		authRejections: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "auth_rejections_total",
				Help: "Bearer tokens rejected by reason",
			},
			[]string{"reason"},
		),
	}
	m.registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.duration,
		m.inFlight,
		m.rlDecisions,
		m.rlDegraded,
		m.features,
		m.traceSpans,
		m.traceRecorded,
		m.published,
		m.consumed,
		m.authRejections,
	)
	for _, f := range allFeatures {
		m.features.WithLabelValues(string(f)).Set(0)
	}
	for _, result := range []string{
		"allow", "deny", "error", "canceled", "skipped",
	} {
		m.rlDecisions.WithLabelValues(result)
	}
	for _, result := range []string{"ok", "error"} {
		m.traceSpans.WithLabelValues(result)
	}
	for _, result := range []string{"published", "nacked", "unroutable", "failed"} {
		m.published.WithLabelValues(result)
	}
	for _, result := range []string{"handled", "unhandled", "rejected", "retried"} {
		m.consumed.WithLabelValues(result)
	}
	for _, reason := range []string{
		"missing", "malformed", "signature", "audience", "issuer", "expired", "other",
	} {
		m.authRejections.WithLabelValues(reason)
	}

	return m
}
