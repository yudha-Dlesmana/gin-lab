package infra

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/uptrace/opentelemetry-go-extra/otelgorm"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// tracedGorm builds the plugin the way NewPostgres does, against no database at
// all: DryRun makes gorm build the SQL without executing it, and WithDryRunTx
// is what makes otelgorm span it anyway. NewPostgres itself cannot be tested
// here — it needs a live Postgres — so what is locked is the plugin's
// configuration and the calling convention around it
func tracedGorm(t *testing.T) (*gorm.DB, *tracetest.SpanRecorder) {
	t.Helper()

	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))

	// otelgorm.NewPlugin resolves otel.GetTracerProvider() once, at
	// construction. Setting the global after the plugin is built leaves it
	// bound to the noop provider for the life of the process
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	db, err := gorm.Open(
		postgres.New(postgres.Config{DSN: "postgres://u:p@127.0.0.1:1/none?sslmode=disable"}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true},
	)
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	if err := db.Use(otelgorm.NewPlugin(
		otelgorm.WithDBName("boilerplate"),
		otelgorm.WithoutQueryVariables(),
		otelgorm.WithoutMetrics(),
		otelgorm.WithDryRunTx(),
	)); err != nil {
		t.Fatalf("db.Use: %v", err)
	}

	return db, rec
}

type thing struct{ ID int }

// The rule every repository method has to follow. A method that takes ctx and
// forgets to pass it produces a span that is not wrong, not an error, and not
// attached to anything — a trace with a hole where the query was, and a second
// trace containing nothing but the query
func TestRepositoryContextDecidesWhetherTheQuerySpanHasAParent(t *testing.T) {
	db, rec := tracedGorm(t)
	tracer := otel.GetTracerProvider().Tracer("test")

	ctx, request := tracer.Start(context.Background(), "GET /things")

	var row thing
	db.WithContext(ctx).Table("things").Where("id = ?", 42).Find(&row)
	db.Table("things").Where("id = ?", 42).Find(&row)

	request.End()

	spans := rec.Ended()
	if len(spans) != 3 {
		t.Fatalf("len(spans) = %d, want 3 (two queries and the request)", len(spans))
	}

	withCtx, withoutCtx := spans[0], spans[1]
	if !withCtx.Parent().IsValid() {
		t.Error("db.WithContext(ctx) produced a span with no parent")
	}
	if withCtx.SpanContext().TraceID() != request.SpanContext().TraceID() {
		t.Error("the query landed in a different trace than the request that caused it")
	}
	if withoutCtx.Parent().IsValid() {
		t.Error("a query with no WithContext gained a parent, so this proves nothing")
	}
	if withoutCtx.SpanContext().TraceID() == request.SpanContext().TraceID() {
		t.Error("dropping ctx still joined the request trace: the rule is not load-bearing " +
			"and the comment claiming it is should go")
	}
}

// WithoutQueryVariables is what keeps bound values out of db.statement. Without
// it the email in a WHERE and the hash in an INSERT travel to whatever the
// collector forwards to, and no retention policy here can reach them
func TestQuerySpansCarryTheStatementWithoutItsValues(t *testing.T) {
	db, rec := tracedGorm(t)

	var row thing
	db.WithContext(context.Background()).
		Table("things").
		Where("email = ?", "someone@example.com").
		Find(&row)

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("len(spans) = %d, want 1", len(spans))
	}

	var statement string
	for _, a := range spans[0].Attributes() {
		if a.Key == "db.statement" {
			statement = a.Value.AsString()
		}
	}
	if statement == "" {
		t.Fatal("the query span carries no db.statement")
	}
	if strings.Contains(statement, "someone@example.com") {
		t.Errorf("db.statement leaked a bound value: %q", statement)
	}
	if !strings.Contains(strings.ToUpper(statement), "SELECT") {
		t.Errorf("db.statement = %q, want the statement shape to survive masking", statement)
	}
}

// captureJSON installs a JSON handler and returns the lines it collects.
// JSON on purpose: a TextHandler renders a duration as 92.402454ms whatever the
// attribute is, so the difference this test exists for is invisible under it —
// and JSON is the only format production writes.
func captureJSON(t *testing.T) *bytes.Buffer {
	t.Helper()

	buf := &bytes.Buffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	return buf
}

// The slow-query line is where elapsed is actually read: latency says the
// request was slow, elapsed says which query made it so, and comparing the two
// is the first move anyone makes. A raw nanosecond count on one side of that
// comparison is the same defect the access log's latency had — invisible in
// development, because only JSON renders slog.Duration as a bare number.
func TestGormElapsedStatesItsUnit(t *testing.T) {
	buf := captureJSON(t)

	l := gormLogger{level: logger.Warn, slowThreshold: time.Millisecond}
	l.Trace(
		context.Background(),
		time.Now().Add(-2*time.Second),
		func() (string, int64) { return "SELECT 1", 1 },
		nil,
	)

	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("unmarshal %s: %v", buf.String(), err)
	}
	if line["msg"] != "slow query" {
		t.Fatalf("msg = %v, want the slow query line: %s", line["msg"], buf.String())
	}

	elapsed, ok := line["elapsed"].(string)
	if !ok {
		t.Fatalf("elapsed = %#v, want a string: slog.Duration writes raw nanoseconds in "+
			"JSON and nothing on the line says so", line["elapsed"])
	}
	if _, err := time.ParseDuration(elapsed); err != nil {
		t.Errorf("elapsed = %q, want something time.ParseDuration accepts", elapsed)
	}
}
