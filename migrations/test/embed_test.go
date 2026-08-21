package migrations_test

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4/source/iofs"

	. "gin-boilerplate/migrations"
)

func sqlOnDisk(t *testing.T) []string {
	t.Helper()

	entries, err := os.ReadDir("..")
	if err != nil {
		t.Fatalf("read the migrations directory: %v", err)
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		names = append(names, e.Name())
	}
	slices.Sort(names)

	return names
}

func sqlEmbedded(t *testing.T) []string {
	t.Helper()

	names, err := fs.Glob(FS, "*.sql")
	if err != nil {
		t.Fatalf("glob the embedded FS: %v", err)
	}
	slices.Sort(names)

	return names
}

func TestEveryMigrationOnDiskIsEmbedded(t *testing.T) {
	disk := sqlOnDisk(t)
	baked := sqlEmbedded(t)

	if len(disk) == 0 {
		t.Fatal("no .sql file in migrations/: every test below would pass without asserting anything")
	}

	for _, name := range disk {
		if !slices.Contains(baked, name) {
			t.Errorf("%s is on disk but not in the embedded FS: the binary then carries a schema "+
				"older than the repository, and the init container applies that older schema "+
				"without complaining about the difference", name)
		}
	}
	for _, name := range baked {
		if !slices.Contains(disk, name) {
			t.Errorf("%s is embedded but no longer on disk", name)
		}
	}
}

func TestEveryMigrationHasBothDirections(t *testing.T) {
	directions := make(map[string][]string)

	for _, name := range sqlEmbedded(t) {
		version, _, found := strings.Cut(name, "_")
		if !found {
			t.Errorf("%s has no version prefix: golang-migrate refuses the whole directory over "+
				"one unparseable name", name)

			continue
		}

		switch {
		case strings.HasSuffix(name, ".up.sql"):
			directions[version] = append(directions[version], "up")
		case strings.HasSuffix(name, ".down.sql"):
			directions[version] = append(directions[version], "down")
		default:
			t.Errorf("%s is neither .up.sql nor .down.sql", name)
		}
	}

	for version, got := range directions {
		if !slices.Contains(got, "up") {
			t.Errorf("migration %s has no .up.sql", version)
		}
		if !slices.Contains(got, "down") {
			t.Errorf("migration %s has no .down.sql: `make migrate-down` cannot undo it, so the "+
				"only way back out of a bad release is a statement typed by hand against the "+
				"live database", version)
		}
	}
}

func TestTheSourceDriverReadsEveryEmbeddedVersion(t *testing.T) {
	src, err := iofs.New(FS, ".")
	if err != nil {
		t.Fatalf("iofs.New: %v — either the embed pattern or the path handed to iofs is wrong, "+
			"and the init container reports \"no migration found\" as if the files were missing", err)
	}
	t.Cleanup(func() { _ = src.Close() })

	reported := make(map[uint]bool)

	version, err := src.First()
	for err == nil {
		if _, _, readErr := src.ReadUp(version); readErr != nil {
			t.Errorf("version %d has no readable up migration (%v): the driver knows the version "+
				"from its .down.sql alone, and `Up()` would step over it", version, readErr)
		}
		reported[version] = true
		version, err = src.Next(version)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("walking the migrations stopped with %v, want the end-of-iteration signal", err)
	}

	for _, name := range sqlEmbedded(t) {
		prefix, _, _ := strings.Cut(name, "_")

		n, convErr := strconv.ParseUint(prefix, 10, 64)
		if convErr != nil {
			t.Errorf("%s does not begin with a numeric version: golang-migrate skips the file in "+
				"silence and the schema it carries is never applied", name)

			continue
		}
		if !reported[uint(n)] {
			t.Errorf("%s is embedded but the source driver never reports version %d", name, n)
		}
	}
}
