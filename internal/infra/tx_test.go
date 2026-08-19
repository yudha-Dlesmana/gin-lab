package infra

import (
	"context"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// unreachableGorm returns a usable *gorm.DB that never dials: every test here
// only cares about which pool a query would be sent to, not about its answer.
func unreachableGorm(t *testing.T, database string) *gorm.DB {
	t.Helper()

	db, err := gorm.Open(
		postgres.New(postgres.Config{
			DSN: "postgres://u:p@127.0.0.1:1/" + database + "?sslmode=disable",
		}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true},
	)
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}

	return db
}

func TestWithoutATransactionConnFallsBackToThePool(t *testing.T) {
	pool := unreachableGorm(t, "pool")

	got := Conn(context.Background(), pool)

	if got.Statement.ConnPool != pool.ConnPool {
		t.Error("Conn returned a session on some other pool: with no transaction in the " +
			"context the repository has to talk to the connection it was built with")
	}
}

func TestConnCarriesTheCallersContext(t *testing.T) {
	pool := unreachableGorm(t, "pool")

	type ctxKey struct{}
	ctx := context.WithValue(context.Background(), ctxKey{}, "carried")

	got := Conn(ctx, pool)

	if got.Statement.Context.Value(ctxKey{}) != "carried" {
		t.Error("the context did not reach the statement: cancellation, deadlines and the " +
			"trace span all travel that way, so a dropped context silently unbounds the query")
	}
}

func TestATransactionInTheContextWinsOverThePool(t *testing.T) {
	pool := unreachableGorm(t, "pool")
	tx := unreachableGorm(t, "tx")

	got := Conn(context.WithValue(context.Background(), txKey{}, tx), pool)

	if got.Statement.ConnPool != tx.ConnPool {
		t.Error("Conn ignored the transaction carried by the context: every write in the " +
			"block would commit on its own, which is the whole failure the seam exists to prevent")
	}
}

func TestTheTransactionKeyCannotBeSetByAccident(t *testing.T) {
	pool := unreachableGorm(t, "pool")

	type txKey struct{} // a same-shaped key from another package must not collide

	got := Conn(context.WithValue(context.Background(), txKey{}, unreachableGorm(t, "tx")), pool)

	if got.Statement.ConnPool != pool.ConnPool {
		t.Error("a struct{} key declared elsewhere reached the transaction slot: context keys " +
			"are compared by type identity, and this test fails only if txKey stops being private")
	}
}

func TestAValueThatIsNotAGormDBIsIgnoredRatherThanPanicking(t *testing.T) {
	pool := unreachableGorm(t, "pool")

	got := Conn(context.WithValue(context.Background(), txKey{}, "not a db"), pool)

	if got.Statement.ConnPool != pool.ConnPool {
		t.Error("a bad value under the transaction key changed where the query goes; the type " +
			"assertion has to fail closed, onto the pool")
	}
}

func TestRunReportsTheFailureToStartATransaction(t *testing.T) {
	called := false

	err := NewTx(unreachableGorm(t, "pool")).Run(
		context.Background(),
		func(context.Context) error {
			called = true

			return nil
		},
	)

	if err == nil {
		t.Fatal("Run returned nil against a database that cannot be dialled: the caller would " +
			"believe the work was committed")
	}
	if called {
		t.Error("the callback ran even though the transaction never began: its writes would " +
			"land outside any transaction")
	}
}
