package tracing

import (
	"context"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type countingProcessor struct {
	rec Recorder
}

var _ sdktrace.SpanProcessor = countingProcessor{}

func (countingProcessor) OnStart(context.Context, sdktrace.ReadWriteSpan) {}

func (p countingProcessor) OnEnd(sdktrace.ReadOnlySpan) {
	p.rec.TraceRecorded(1)
}

func (countingProcessor) Shutdown(context.Context) error { return nil }

func (countingProcessor) ForceFlush(context.Context) error { return nil }
