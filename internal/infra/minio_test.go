package infra

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gin-boilerplate/internal/config"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// fakeS3 answers the bucket check NewMinio performs at startup and keeps the
// headers it received, which is where the outbound traceparent shows up
func fakeS3(t *testing.T) (*httptest.Server, *http.Header) {
	t.Helper()

	var seen http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()

		// minio-go asks for the bucket location before anything else and
		// parses the reply as XML; an empty 200 there fails as EOF
		if r.URL.Query().Has("location") {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>` +
				`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	return srv, &seen
}

func tracedGlobals(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()

	rec := tracetest.NewSpanRecorder()
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()

	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	return rec
}

func minioConfig(srv *httptest.Server) config.MinioConfig {
	return config.MinioConfig{
		Endpoint:  strings.TrimPrefix(srv.URL, "http://"),
		AccessKey: "access",
		SecretKey: config.Secret("secret"),
		Bucket:    "boilerplate",
		UseSSL:    false,
	}
}

// minio-go ships no instrumentation of its own, so the only place tracing can
// attach is Options.Transport. Forgetting it is silent: every call still works
// and simply never appears in a trace.
//
// What no test can catch is wrapping the wrong base. otelhttp.NewTransport must
// wrap minio.DefaultTransport(secure), not http.DefaultTransport: minio raises
// MaxIdleConnsPerHost to 16 and disables compression so object bodies are not
// gunzipped behind its back, and the client keeps the transport private
func TestMinioClientIsTraced(t *testing.T) {
	rec := tracedGlobals(t)
	srv, _ := fakeS3(t)

	ctx, request := otel.GetTracerProvider().Tracer("test").Start(context.Background(), "startup")

	if _, err := NewMinio(ctx, minioConfig(srv)); err != nil {
		t.Fatalf("NewMinio: %v", err)
	}
	request.End()

	var client sdktrace.ReadOnlySpan
	for _, s := range rec.Ended() {
		if s.SpanKind() == 3 { // trace.SpanKindClient
			client = s
			break
		}
	}
	if client == nil {
		t.Fatal("the bucket check produced no client span: Options.Transport is not wrapped")
	}
	if client.SpanContext().TraceID() != request.SpanContext().TraceID() {
		t.Error("the MinIO call landed in a different trace than the caller")
	}
}

// The transport is also where the outbound traceparent comes from. Without it
// MinIO — or any S3 gateway in front of it — sees an unrelated request, and the
// trace stops at this service's own span
func TestMinioRequestsCarryTraceparent(t *testing.T) {
	tracedGlobals(t)
	srv, seen := fakeS3(t)

	ctx, request := otel.GetTracerProvider().Tracer("test").Start(context.Background(), "startup")
	defer request.End()

	if _, err := NewMinio(ctx, minioConfig(srv)); err != nil {
		t.Fatalf("NewMinio: %v", err)
	}

	got := seen.Get("traceparent")
	if got == "" {
		t.Fatal("no traceparent on the outbound request")
	}
	if !strings.Contains(got, request.SpanContext().TraceID().String()) {
		t.Errorf("traceparent = %q, want it to carry trace id %s",
			got, request.SpanContext().TraceID())
	}
}
