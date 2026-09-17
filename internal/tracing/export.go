package tracing

import (
	"context"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type Recorder interface {
	TraceExport(span int, err error)
	TraceRecorded(spans int)
}

type measuredExporter struct {
	sdktrace.SpanExporter
	rec Recorder
}

func (e measuredExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	err := e.SpanExporter.ExportSpans(ctx, spans)

	e.rec.TraceExport(len(spans), err)

	return err
}
