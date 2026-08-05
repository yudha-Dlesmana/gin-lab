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

// tracedRepo builds a repository over no database at all: DryRun makes gorm
// build the SQL without executing it, and WithDryRunTx is what makes otelgorm
// span it anyway.
//
// One caveat if this file ever grows assertions about the SQL itself: DryRun
// does not reset Statement.SQL between calls on a reused query builder, so a
// chain that runs two queries off one builder reports the first one's SQL
// twice. List avoids it with Session(&gorm.Session{}); a future method that
// forgets would be misreported here rather than caught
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

// The rule the whole tracing item rests on. A method that takes ctx and forgets
// to hand it to WithContext still returns the right rows — it only emits a span
// with no parent, which lands in a trace of its own that nobody opens. Reading
// the code cannot catch that; the parent link can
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

// Create is the only method that mints an ID. xid is used rather than a
// sequence so the value is safe in a URL and carries no row count, and because
// it sorts by time — which is what makes List's ORDER BY id DESC mean "newest
// first" instead of "arbitrary"
func TestCreateAssignsASortableID(t *testing.T) {
	repo, _ := tracedRepo(t)

	first := Example{Username: "a"}
	second := Example{Username: "b"}

	// the insert itself cannot succeed here — Create opens a transaction, and
	// DryRun still dials for that. The ID is assigned before the query runs,
	// which is the whole point: it is the repository's, not the database's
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

// translate is the boundary that keeps pgconn and gorm inside this file. Every
// caller above it matches on the sentinels, so a driver error arriving unmapped
// would surface as a 500 for what is really a 404 or a 409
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

// A different SQLSTATE must not be read as a conflict: 23503 is a foreign key
// violation, and reporting it as "username already taken" sends whoever is
// debugging in exactly the wrong direction
func TestTranslateOnlyTreats23505AsAConflict(t *testing.T) {
	foreignKey := &pgconn.PgError{Code: "23503"}

	if got := translate(foreignKey); errors.Is(got, ErrUsernameTaken) {
		t.Error("a foreign key violation was reported as a taken username")
	}
}
