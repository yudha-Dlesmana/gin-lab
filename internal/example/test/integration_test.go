//go:build integration

package example_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/redis/go-redis/v9"
	"github.com/rs/xid"
	"gorm.io/gorm"

	"gin-boilerplate/internal/apperror"
	"gin-boilerplate/internal/config"
	. "gin-boilerplate/internal/example"
	"gin-boilerplate/internal/httpclient"
	"gin-boilerplate/internal/infra"
	"gin-boilerplate/internal/transaction"
	"gin-boilerplate/migrations"

	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"

	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
)

var (
	db  *gorm.DB
	rdb *redis.Client
)

func TestMain(m *testing.M) {
	ctx := context.Background()

	stop, err := start(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "start dependencies: %v\n", err)
		stop()
		os.Exit(1)
	}

	code := m.Run()
	stop()
	os.Exit(code)
}

func start(ctx context.Context) (func(), error) {
	var stops []func()
	stop := func() {
		for _, s := range stops {
			s()
		}
	}

	pg, err := tcpostgres.Run(ctx, "postgres:18",
		tcpostgres.WithDatabase("boilerplate"),
		tcpostgres.WithUsername("app"),
		tcpostgres.WithPassword("integration-only"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		return stop, fmt.Errorf("postgres: %w", err)
	}
	stops = append(stops, func() { _ = pg.Terminate(context.Background()) })

	rd, err := tcredis.Run(ctx, "redis:8-alpine")
	if err != nil {
		return stop, fmt.Errorf("redis: %w", err)
	}
	stops = append(stops, func() { _ = rd.Terminate(context.Background()) })

	host, err := pg.Host(ctx)
	if err != nil {
		return stop, err
	}
	port, err := pg.MappedPort(ctx, "5432/tcp")
	if err != nil {
		return stop, err
	}
	cfg := config.PostgresConfig{
		Host: host, Port: port.Port(), Name: "boilerplate", User: "app",
		Password: config.Secret("integration-only"), SSLMode: "disable",
		MaxOpenConnections: 20, MaxIdleConnections: 5, ConnectionMaxLifeTime: time.Minute,
	}

	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return stop, err
	}
	mg, err := migrate.NewWithSourceInstance("iofs", src, cfg.MigrateDSN())
	if err != nil {
		return stop, err
	}
	if err := mg.Up(); err != nil {
		return stop, fmt.Errorf("migrate: %w", err)
	}
	_, _ = mg.Close()

	if db, err = infra.NewPostgres(ctx, cfg); err != nil {
		return stop, err
	}

	addr, err := rd.ConnectionString(ctx)
	if err != nil {
		return stop, err
	}
	opt, err := redis.ParseURL(addr)
	if err != nil {
		return stop, err
	}
	rdb = redis.NewClient(opt)
	stops = append(stops, func() { _ = rdb.Close() })

	return stop, nil
}

// resource inserts a row only this test touches, so tests can run in any order
// and never fight over the seeded stock.
func resource(t *testing.T, available int32, unit int64, discount int32) string {
	t.Helper()

	code := "t-" + xid.New().String()[12:]
	r := Resource{Code: code, Name: code, Tier: ResourceTierTierA, Available: available, UnitCents: unit, Discount: discount}
	if err := db.Create(&r).Error; err != nil {
		t.Fatalf("insert resource: %v", err)
	}

	return code
}

func available(t *testing.T, code string) int32 {
	t.Helper()

	var r Resource
	if err := db.First(&r, "code = ?", code).Error; err != nil {
		t.Fatalf("read %s: %v", code, err)
	}

	return r.Available
}

func statusOf(t *testing.T, id string) RequestStatus {
	t.Helper()

	var r Request
	if err := db.First(&r, "id = ?", id).Error; err != nil {
		t.Fatalf("read request %s: %v", id, err)
	}

	return r.Status
}

func requestsOf(t *testing.T, requester string) int64 {
	t.Helper()

	var n int64
	if err := db.Model(&Request{}).Where("requester = ?", requester).Count(&n).Error; err != nil {
		t.Fatal(err)
	}

	return n
}

type settlement struct {
	calls  atomic.Int32
	status atomic.Int32
	before func()
	url    string
}

func newSettlement(t *testing.T, status int) *settlement {
	t.Helper()

	s := &settlement{}
	s.status.Store(int32(status))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.calls.Add(1)
		if s.before != nil {
			s.before()
		}
		w.WriteHeader(int(s.status.Load()))
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL

	return s
}

func service(t *testing.T, cache *Cache, settle *settlement) *Service {
	t.Helper()

	var gw *Gateway
	if settle != nil {
		client := httpclient.New(config.OutboundConfig{
			Timeout: time.Second, MaxAttempts: 1, RetryBaseDelay: 10 * time.Millisecond,
			BreakerFailures: 1000, BreakerReset: time.Second,
		}, settle.url)
		t.Cleanup(func() { _ = client.Close() })
		gw = NewGateway(client)
	}
	if cache == nil {
		cache = NewCache(nil, "")
	}

	return NewService(NewRepository(db), transaction.NewTx(db), cache, nil, gw, NewStorage(nil, ""))
}

func key() string { return xid.New().String() }

func TestCreatingARequestReservesStockAndPricesFromTheCatalog(t *testing.T) {
	ctx := context.Background()
	a := resource(t, 10, 45000, 5)
	svc := service(t, nil, nil)

	req, replayed, err := svc.CreateRequest(ctx, "u-create", key(), []LineQty{Line(a, 2), Line(a, 1)})
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}

	if replayed || req.Status != RequestStatusPending {
		t.Errorf("replayed=%v status=%s, want a fresh pending request", replayed, req.Status)
	}
	if len(req.RequestLines) != 1 || req.RequestLines[0].Qty != 3 {
		t.Errorf("lines = %+v, want one merged line of 3", req.RequestLines)
	}
	if req.AmountCents != 128250 {
		t.Errorf("AmountCents = %d, want 128250 (3 × 45000 less 5%%)", req.AmountCents)
	}
	if got := available(t, a); got != 7 {
		t.Errorf("available = %d, want 7", got)
	}
}

func TestAShortLineRollsBackEveryReservationAndWritesNoRequest(t *testing.T) {
	ctx := context.Background()
	plenty := resource(t, 10, 1000, 0)
	scarce := resource(t, 1, 1000, 0)
	svc := service(t, nil, nil)

	_, _, err := svc.CreateRequest(ctx, "u-short", key(), []LineQty{Line(plenty, 2), Line(scarce, 5)})

	if !apperror.IsCode(err, apperror.CodeConflict) {
		t.Fatalf("err = %v, want CONFLICT", err)
	}
	if got := available(t, plenty); got != 10 {
		t.Errorf("available(%s) = %d, want 10: its reservation ran before the short line failed "+
			"and must be undone by the same transaction", plenty, got)
	}
	if n := requestsOf(t, "u-short"); n != 0 {
		t.Errorf("%d requests written, want none", n)
	}
}

func TestConcurrentRequestsNeverSellMoreThanIsAvailable(t *testing.T) {
	ctx := context.Background()
	code := resource(t, 3, 1000, 0)
	svc := service(t, nil, nil)

	var ok, conflict atomic.Int32
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			_, _, err := svc.CreateRequest(ctx, "u-race", key(), []LineQty{Line(code, 1)})
			switch {
			case err == nil:
				ok.Add(1)
			case apperror.IsCode(err, apperror.CodeConflict):
				conflict.Add(1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()

	if ok.Load() != 3 || conflict.Load() != 7 {
		t.Errorf("ok=%d conflict=%d, want 3 and 7", ok.Load(), conflict.Load())
	}
	if got := available(t, code); got != 0 {
		t.Errorf("available = %d, want 0", got)
	}
}

func TestOppositeLineOrdersDoNotDeadlock(t *testing.T) {
	ctx := context.Background()
	a := resource(t, 1000, 1000, 0)
	b := resource(t, 1000, 1000, 0)
	svc := service(t, nil, nil)

	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for i := range 40 {
		lines := []LineQty{Line(a, 1), Line(b, 1)}
		if i%2 == 1 {
			lines = []LineQty{Line(b, 1), Line(a, 1)}
		}
		wg.Go(func() {
			if _, _, err := svc.CreateRequest(ctx, "u-order", key(), lines); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Errorf("CreateRequest: %v", err)
	}
	if got := available(t, a); got != 960 {
		t.Errorf("available(a) = %d, want 960", got)
	}
}

func TestTheSameIdempotencyKeyReplaysTheFirstRequest(t *testing.T) {
	ctx := context.Background()
	code := resource(t, 10, 1000, 0)
	svc := service(t, NewCache(rdb, "it"), nil)
	k := key()

	first, replayed, err := svc.CreateRequest(ctx, "u-idem", k, []LineQty{Line(code, 2)})
	if err != nil || replayed {
		t.Fatalf("first = (%v, %v)", replayed, err)
	}
	again, replayed, err := svc.CreateRequest(ctx, "u-idem", k, []LineQty{Line(code, 2)})
	if err != nil {
		t.Fatalf("second: %v", err)
	}

	if !replayed || again.ID != first.ID {
		t.Errorf("second = (%s, replayed=%v), want %s replayed", again.ID, replayed, first.ID)
	}
	if got := available(t, code); got != 8 {
		t.Errorf("available = %d, want 8: a replay must not reserve again", got)
	}
}

func TestAFailedRequestReleasesItsIdempotencyKey(t *testing.T) {
	ctx := context.Background()
	code := resource(t, 1, 1000, 0)
	svc := service(t, NewCache(rdb, "it"), nil)
	k := key()

	if _, _, err := svc.CreateRequest(ctx, "u-release", k, []LineQty{Line(code, 5)}); !apperror.IsCode(err, apperror.CodeConflict) {
		t.Fatalf("first = %v, want CONFLICT", err)
	}
	_, replayed, err := svc.CreateRequest(ctx, "u-release", k, []LineQty{Line(code, 1)})

	if err != nil || replayed {
		t.Errorf("retry with the same key = (replayed=%v, %v), want a fresh request: the "+
			"failed attempt must not keep the key", replayed, err)
	}
}

func TestTheSameKeyFromAnotherRequesterIsAnotherRequest(t *testing.T) {
	ctx := context.Background()
	code := resource(t, 10, 1000, 0)
	svc := service(t, NewCache(rdb, "it"), nil)
	k := key()

	a, _, err := svc.CreateRequest(ctx, "u-one", k, []LineQty{Line(code, 1)})
	if err != nil {
		t.Fatal(err)
	}
	b, replayed, err := svc.CreateRequest(ctx, "u-two", k, []LineQty{Line(code, 1)})
	if err != nil {
		t.Fatal(err)
	}

	if replayed || a.ID == b.ID {
		t.Errorf("u-two received u-one's request %s", a.ID)
	}
}

func TestCancellingReleasesStockOnce(t *testing.T) {
	ctx := context.Background()
	code := resource(t, 10, 1000, 0)
	svc := service(t, nil, nil)

	req, _, err := svc.CreateRequest(ctx, "u-cancel", key(), []LineQty{Line(code, 4)})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.CancelRequest(ctx, req.ID, "someone-else"); !apperror.IsCode(err, apperror.CodeNotFound) {
		t.Errorf("cancel by another requester = %v, want NOT_FOUND", err)
	}
	got, err := svc.CancelRequest(ctx, req.ID, "u-cancel")
	if err != nil || got.Status != RequestStatusCancelled {
		t.Fatalf("cancel = (%s, %v)", got.Status, err)
	}
	if _, err := svc.CancelRequest(ctx, req.ID, "u-cancel"); !apperror.IsCode(err, apperror.CodeConflict) {
		t.Errorf("second cancel = %v, want CONFLICT", err)
	}
	if a := available(t, code); a != 10 {
		t.Errorf("available = %d, want 10 after one release", a)
	}
}

func TestOnlyTheOwnerReadsARequest(t *testing.T) {
	ctx := context.Background()
	code := resource(t, 10, 1000, 0)
	svc := service(t, NewCache(rdb, "it"), nil)

	req, _, err := svc.CreateRequest(ctx, "u-owner", key(), []LineQty{Line(code, 1)})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.GetRequest(ctx, req.ID, "u-owner"); err != nil {
		t.Errorf("owner: %v", err)
	}
	if _, err := svc.GetRequest(ctx, req.ID, "u-intruder"); !apperror.IsCode(err, apperror.CodeNotFound) {
		t.Errorf("another requester (served from the cache) = %v, want NOT_FOUND", err)
	}
}

func created(req Request, k string) RequestCreatedEvent { return NewRequestCreated(req, k) }

func TestAnAcceptedSettlementSettlesOnce(t *testing.T) {
	ctx := context.Background()
	code := resource(t, 10, 1000, 0)
	settle := newSettlement(t, http.StatusOK)
	svc := service(t, nil, settle)
	k := key()

	req, _, err := svc.CreateRequest(ctx, "u-settle", k, []LineQty{Line(code, 2)})
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if err := svc.ProcessCreated(ctx, created(req, k)); err != nil {
			t.Fatalf("ProcessCreated: %v", err)
		}
	}

	if s := statusOf(t, req.ID); s != RequestStatusSettled {
		t.Errorf("status = %s, want settled", s)
	}
	if n := settle.calls.Load(); n != 1 {
		t.Errorf("settlement called %d times, want 1: a redelivered event must see the status "+
			"and stop", n)
	}
}

func TestARejectedSettlementFailsTheRequestAndReleasesStockOnce(t *testing.T) {
	ctx := context.Background()
	code := resource(t, 10, 1000, 0)
	settle := newSettlement(t, http.StatusUnprocessableEntity)
	svc := service(t, nil, settle)
	k := key()

	req, _, err := svc.CreateRequest(ctx, "u-reject", k, []LineQty{Line(code, 3)})
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if err := svc.ProcessCreated(ctx, created(req, k)); err != nil {
			t.Fatalf("ProcessCreated = %v, want nil: a refusal is handled, not retried", err)
		}
	}

	if s := statusOf(t, req.ID); s != RequestStatusFailed {
		t.Errorf("status = %s, want failed", s)
	}
	if a := available(t, code); a != 10 {
		t.Errorf("available = %d, want 10: stock released exactly once", a)
	}
}

func TestAnUnreachableSettlementLeavesTheRequestPendingForARetry(t *testing.T) {
	ctx := context.Background()
	code := resource(t, 10, 1000, 0)
	settle := newSettlement(t, http.StatusServiceUnavailable)
	svc := service(t, nil, settle)
	k := key()

	req, _, err := svc.CreateRequest(ctx, "u-down", k, []LineQty{Line(code, 3)})
	if err != nil {
		t.Fatal(err)
	}

	err = svc.ProcessCreated(ctx, created(req, k))

	if err == nil || errors.Is(err, ErrSettlementRejected) {
		t.Fatalf("err = %v, want a transient error the broker retries", err)
	}
	if s := statusOf(t, req.ID); s != RequestStatusPending {
		t.Errorf("status = %s, want pending", s)
	}
	if a := available(t, code); a != 7 {
		t.Errorf("available = %d, want 7: stock stays reserved while settlement is retried", a)
	}

	settle.status.Store(http.StatusOK)
	if err := svc.ProcessCreated(ctx, created(req, k)); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if s := statusOf(t, req.ID); s != RequestStatusSettled {
		t.Errorf("status after the retry = %s, want settled", s)
	}
}

func TestACancelledRequestIsNeverSentToSettlement(t *testing.T) {
	ctx := context.Background()
	code := resource(t, 10, 1000, 0)
	settle := newSettlement(t, http.StatusOK)
	svc := service(t, nil, settle)
	k := key()

	req, _, err := svc.CreateRequest(ctx, "u-cancelfirst", k, []LineQty{Line(code, 1)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CancelRequest(ctx, req.ID, "u-cancelfirst"); err != nil {
		t.Fatal(err)
	}

	if err := svc.ProcessCreated(ctx, created(req, k)); err != nil {
		t.Fatalf("ProcessCreated: %v", err)
	}
	if n := settle.calls.Load(); n != 0 {
		t.Errorf("settlement called %d times for a cancelled request", n)
	}
	if s := statusOf(t, req.ID); s != RequestStatusCancelled {
		t.Errorf("status = %s, want cancelled", s)
	}
}

func TestARefusalRacingACancelReleasesStockOnce(t *testing.T) {
	ctx := context.Background()
	code := resource(t, 10, 1000, 0)
	settle := newSettlement(t, http.StatusUnprocessableEntity)
	svc := service(t, nil, settle)
	k := key()

	req, _, err := svc.CreateRequest(ctx, "u-racecancel", k, []LineQty{Line(code, 4)})
	if err != nil {
		t.Fatal(err)
	}
	settle.before = func() {
		if _, err := svc.CancelRequest(ctx, req.ID, "u-racecancel"); err != nil {
			t.Errorf("cancel during settlement: %v", err)
		}
	}

	if err := svc.ProcessCreated(ctx, created(req, k)); err != nil {
		t.Fatalf("ProcessCreated: %v", err)
	}

	if s := statusOf(t, req.ID); s != RequestStatusCancelled {
		t.Errorf("status = %s, want cancelled: the refusal arrived after the cancel", s)
	}
	if a := available(t, code); a != 10 {
		t.Errorf("available = %d, want 10: the cancel already released this stock, so the "+
			"refusal must not release it a second time", a)
	}
}

func TestConcurrentCancelsReleaseStockOnce(t *testing.T) {
	ctx := context.Background()
	code := resource(t, 10, 1000, 0)
	svc := service(t, nil, nil)

	req, _, err := svc.CreateRequest(ctx, "u-doublecancel", key(), []LineQty{Line(code, 4)})
	if err != nil {
		t.Fatal(err)
	}

	var ok atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 20 {
		wg.Go(func() {
			<-start
			if _, err := svc.CancelRequest(ctx, req.ID, "u-doublecancel"); err == nil {
				ok.Add(1)
			} else if !apperror.IsCode(err, apperror.CodeConflict) {
				t.Errorf("cancel: %v", err)
			}
		})
	}
	close(start)
	wg.Wait()

	if ok.Load() != 1 {
		t.Errorf("%d cancels succeeded, want 1", ok.Load())
	}
	if a := available(t, code); a != 10 {
		t.Errorf("available = %d, want 10", a)
	}
}
