//go:build integration

package app_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"gorm.io/gorm"

	"gin-boilerplate/internal/infra"
	"gin-boilerplate/internal/transaction"
)

// livePostgres opens its own pool against the container started by TestMain, so
// a failing assertion here cannot leave the App's own handles half-closed.
func livePostgres(t *testing.T) *gorm.DB {
	t.Helper()

	db, err := infra.NewPostgres(context.Background(), live.Postgres)
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err != nil {
			t.Errorf("sql.DB: %v", err)

			return
		}
		if err := sqlDB.Close(); err != nil {
			t.Errorf("close pool: %v", err)
		}
	})

	return db
}

// txTable creates a table this file owns outright. It is not a migration: the
// point is to write real rows through a real transaction, not to model anything.
func txTable(t *testing.T, db *gorm.DB, name string) {
	t.Helper()

	if err := db.Exec(fmt.Sprintf(`CREATE TABLE %s (id text primary key)`, name)).Error; err != nil {
		t.Fatalf("create table %s: %v", name, err)
	}
	t.Cleanup(func() {
		if err := db.Exec(fmt.Sprintf(`DROP TABLE %s`, name)).Error; err != nil {
			t.Errorf("drop table %s: %v", name, err)
		}
	})
}

func rowCount(t *testing.T, db *gorm.DB, table string) int64 {
	t.Helper()

	var n int64
	if err := db.Table(table).Count(&n).Error; err != nil {
		t.Fatalf("count %s: %v", table, err)
	}

	return n
}

func TestARolledBackTransactionLeavesNothingBehind(t *testing.T) {
	ctx := context.Background()
	db := livePostgres(t)
	txTable(t, db, "tx_rollback")

	refused := errors.New("the closure refused to finish")

	err := transaction.NewTx(db).Run(ctx, func(ctx context.Context) error {
		if err := transaction.Conn(ctx, db).Exec(`INSERT INTO tx_rollback (id) VALUES ('a')`).Error; err != nil {
			return err
		}

		return refused
	})
	if !errors.Is(err, refused) {
		t.Fatalf("Run error = %v, want %v", err, refused)
	}

	if n := rowCount(t, db, "tx_rollback"); n != 0 {
		t.Errorf("%d row(s) survived the rollback: the write reached the pool instead of the transaction, "+
			"so a failing multi-table service leaves half its work committed", n)
	}
}

func TestACommittedTransactionKeepsItsWrites(t *testing.T) {
	ctx := context.Background()
	db := livePostgres(t)
	txTable(t, db, "tx_commit")

	err := transaction.NewTx(db).Run(ctx, func(ctx context.Context) error {
		return transaction.Conn(ctx, db).Exec(`INSERT INTO tx_commit (id) VALUES ('a')`).Error
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if n := rowCount(t, db, "tx_commit"); n != 1 {
		t.Errorf("%d row(s) after a successful Run, want 1: the transaction rolled back a closure that reported success", n)
	}
}

// The assertion that is actually about this repository's seam rather than about
// GORM: inside Run, the accessor a repository calls must hand back the
// transaction, and the pool must still be blind to the write until commit.
func TestTheAccessorInsideRunSeesTheTransactionAndThePoolDoesNot(t *testing.T) {
	ctx := context.Background()
	db := livePostgres(t)
	txTable(t, db, "tx_seam")

	err := transaction.NewTx(db).Run(ctx, func(ctx context.Context) error {
		conn := transaction.Conn(ctx, db)
		if err := conn.Exec(`INSERT INTO tx_seam (id) VALUES ('a')`).Error; err != nil {
			return err
		}

		var inside int64
		if err := conn.Table("tx_seam").Count(&inside).Error; err != nil {
			return err
		}
		if inside != 1 {
			t.Errorf("the accessor sees %d row(s) inside its own transaction, want 1", inside)
		}

		var outside int64
		if err := db.Table("tx_seam").Count(&outside).Error; err != nil {
			return err
		}
		if outside != 0 {
			t.Errorf("the pool sees %d row(s) before commit, want 0: Conn returned the pool, "+
				"so repositories inside Run were never enrolled in the transaction at all", outside)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
}
