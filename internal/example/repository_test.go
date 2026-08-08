package example

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/uptrace/opentelemetry-go-extra/otelgorm"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func tracedRepo(t *testing.T) (*Repository, *tracetest.SpanRecorder) {
	t.Helper()

	rec := tracetest.NewSpanRecorder()
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	db, err := gorm.Open(
		postgres.New(postgres.Config{DSN: "postgres://u:p@127.0.0.1:1/none?sslmode=disable"}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true},
	)
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	if err := db.Use(otelgorm.NewPlugin(
		otelgorm.WithoutQueryVariables(),
		otelgorm.WithoutMetrics(),
		otelgorm.WithDryRunTx(),
	)); err != nil {
		t.Fatalf("db.Use: %v", err)
	}

	return NewRepository(db), rec
}

func TestEveryRepositoryMethodForwardsItsContext(t *testing.T) {
	calls := map[string]func(*Repository, context.Context){
		"Create":       func(r *Repository, ctx context.Context) { _ = r.Create(ctx, &Example{Username: "a"}) },
		"FindByID":     func(r *Repository, ctx context.Context) { _, _ = r.FindByID(ctx, "id") },
		"List":         func(r *Repository, ctx context.Context) { _, _, _ = r.List(ctx, 0, 10) },
		"Update":       func(r *Repository, ctx context.Context) { _, _ = r.Update(ctx, "id", "a") },
		"SetAvatarKey": func(r *Repository, ctx context.Context) { _ = r.SetAvaKey(ctx, "id", "k") },
		"Delete":       func(r *Repository, ctx context.Context) { _, _ = r.Delete(ctx, "id") },
	}

	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			repo, rec := tracedRepo(t)
			tracer := otel.GetTracerProvider().Tracer("test")

			ctx, request := tracer.Start(context.Background(), "GET /api/v1/examples")
			call(repo, ctx)
			request.End()

			spans := rec.Ended()
			if len(spans) < 2 {
				t.Fatalf("len(spans) = %d, want the request plus at least one query", len(spans))
			}

			for _, s := range spans[:len(spans)-1] {
				if !s.Parent().IsValid() {
					t.Errorf("%s produced an orphan span: ctx never reached WithContext", name)
				}
				if s.SpanContext().TraceID() != request.SpanContext().TraceID() {
					t.Errorf("%s put its query in a trace of its own", name)
				}
			}
		})
	}
}

func TestCreateAssignsASortableID(t *testing.T) {
	repo, _ := tracedRepo(t)

	first := Example{Username: "a"}
	second := Example{Username: "b"}

	_ = repo.Create(context.Background(), &first)
	_ = repo.Create(context.Background(), &second)

	if first.ID == "" || second.ID == "" {
		t.Fatal("Create left the ID empty")
	}
	if first.ID == second.ID {
		t.Fatal("two rows were given the same ID")
	}
	if len(first.ID) != 20 {
		t.Errorf("len(ID) = %d, want 20: the column is VARCHAR(20)", len(first.ID))
	}
	if first.ID >= second.ID {
		t.Errorf("IDs do not sort by creation order (%q >= %q), so ORDER BY id DESC "+
			"is not newest-first", first.ID, second.ID)
	}
}

func TestTranslateMapsDriverErrorsToSentinels(t *testing.T) {
	other := errors.New("connection refused")

	tests := map[string]struct {
		in   error
		want error
	}{
		"record not found": {gorm.ErrRecordNotFound, ErrNotFound},
		"unique violation": {&pgconn.PgError{Code: uniqueViolation}, ErrUsernameTaken},
		"wrapped unique violation": {
			gorm.ErrInvalidField, gorm.ErrInvalidField,
		},
		"anything else": {other, other},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := translate(tt.in); !errors.Is(got, tt.want) {
				t.Errorf("translate(%v) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestTranslateOnlyTreats23505AsAConflict(t *testing.T) {
	foreignKey := &pgconn.PgError{Code: "23503"}

	if got := translate(foreignKey); errors.Is(got, ErrUsernameTaken) {
		t.Error("a foreign key violation was reported as a taken username")
	}
}
