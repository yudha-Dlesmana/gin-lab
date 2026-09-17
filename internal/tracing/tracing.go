package tracing

import (
	"context"
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"

	"gin-boilerplate/internal/config"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"
)

type Shutdown func(context.Context) error

func Setup(
	ctx context.Context,
	cfg config.TracingConfig,
	app config.AppConfig,
	rec Recorder,
) (Shutdown, error) {
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		slog.Warn("otel", slog.String("error", err.Error()))
	}))

	res, err := resource.New(ctx, resource.WithAttributes(
		semconv.ServiceName(app.Name),
		semconv.ServiceVersion(app.Version),
	))
	if err != nil {
		return nil, fmt.Errorf("resource: %w", err)
	}

	opts := []sdktrace.TracerProviderOption{
		sdktrace.WithResource(res),
		sdktrace.WithSampler(
			sdktrace.ParentBased(sdktrace.TraceIDRatioBased(cfg.SampleRatio)),
		),
	}

	if rec != nil {
		opts = append(opts, sdktrace.WithSpanProcessor(countingProcessor{rec: rec}))
	}

	if Exporting(cfg) {
		exp, err := otlptracehttp.New(ctx,
			otlptracehttp.WithEndpointURL(cfg.Endpoint),
			otlptracehttp.WithURLPath("/v1/traces"),
		)
		if err != nil {
			return nil, fmt.Errorf("otlp exporter: %w", err)
		}

		var spans sdktrace.SpanExporter = exp
		if rec != nil {
			spans = measuredExporter{SpanExporter: exp, rec: rec}
		}

		opts = append(opts, sdktrace.WithBatcher(spans))
	}

	tp := sdktrace.NewTracerProvider(opts...)

	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	return tp.Shutdown, nil
}

func Exporting(cfg config.TracingConfig) bool { return cfg.Endpoint != "" }
