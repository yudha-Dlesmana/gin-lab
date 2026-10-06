//go:build integration

package migrations_test

import (
	"context"
	"fmt"
	"testing"
	"testing/fstest"

	. "gin-boilerplate/migrations"

	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

func freshDatabase(t *testing.T) string {
	t.Helper()

	ctx := context.Background()
	pg, err := tcpostgres.Run(ctx, "postgres:18",
		tcpostgres.WithDatabase("boilerplate"),
		tcpostgres.WithUsername("app"),
		tcpostgres.WithPassword("integration-only"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatalf("postgres: %v", err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })

	dsn, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("dsn: %v", err)
	}

	return "pgx5" + dsn[len("postgres"):]
}

func versions(n ...int) fstest.MapFS {
	fsys := fstest.MapFS{}
	for _, v := range n {
		name := fmt.Sprintf("%06d_t%d", v, v)
		fsys[name+".up.sql"] = &fstest.MapFile{Data: fmt.Appendf(nil, "CREATE TABLE t%d (id INT);", v)}
		fsys[name+".down.sql"] = &fstest.MapFile{Data: fmt.Appendf(nil, "DROP TABLE t%d;", v)}
	}

	return fsys
}

func apply(t *testing.T, fsys fstest.MapFS, dsn string) Result {
	t.Helper()

	res, err := Apply(fsys, dsn)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	return res
}

func TestTheEmbeddedMigrationsApplyAndThenReportUpToDate(t *testing.T) {
	dsn := freshDatabase(t)

	first, err := Apply(FS, dsn)
	if err != nil || first.Outcome != Migrated {
		t.Fatalf("first Apply = (%+v, %v), want Migrated", first, err)
	}

	again, err := Apply(FS, dsn)
	if err != nil || again.Outcome != UpToDate || again.Version != first.Version {
		t.Errorf("second Apply = (%+v, %v), want UpToDate at version %d", again, err, first.Version)
	}
}

func TestAnOlderBinaryLeavesANewerSchemaAlone(t *testing.T) {
	dsn := freshDatabase(t)

	if res := apply(t, versions(1, 2, 3), dsn); res.Outcome != Migrated || res.Version != 3 {
		t.Fatalf("newer binary = %+v, want Migrated at version 3", res)
	}

	res, err := Apply(versions(1, 2), dsn)
	if err != nil || res.Outcome != SchemaAhead {
		t.Fatalf("older binary = (%+v, %v), want SchemaAhead: kubectl rollout undo starts the "+
			"previous image, its migrate init container fails with 'no migration found for "+
			"version 3', and the rollback never starts a pod", res, err)
	}
	if res.Version != 3 || res.Latest != 2 {
		t.Errorf("older binary = %+v, want Version 3 and Latest 2", res)
	}

	if again := apply(t, versions(1, 2, 3), dsn); again.Outcome != UpToDate || again.Version != 3 {
		t.Errorf("newer binary afterwards = %+v, want the schema untouched at version 3", again)
	}
}

func TestAMissingMigrationBelowTheLatestIsStillAnError(t *testing.T) {
	dsn := freshDatabase(t)

	apply(t, versions(1, 2), dsn)

	res, err := Apply(versions(1, 3), dsn)
	if err == nil {
		t.Errorf("Apply with version 2 missing = %+v, want an error: the schema is not ahead of "+
			"this binary, a migration it should know about is gone", res)
	}
}
