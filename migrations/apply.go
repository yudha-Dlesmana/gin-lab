package migrations

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source"
	"github.com/golang-migrate/migrate/v4/source/iofs"

	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
)

type Outcome int

const (
	Migrated Outcome = iota
	UpToDate
	SchemaAhead
)

type Result struct {
	Outcome Outcome
	Version uint
	Latest  uint
}

func Apply(fsys fs.FS, dsn string) (Result, error) {
	src, err := iofs.New(fsys, ".")
	if err != nil {
		return Result{}, fmt.Errorf("open migrations: %w", err)
	}
	defer func() { _ = src.Close() }()

	latest, err := latestVersion(src)
	if err != nil {
		return Result{}, fmt.Errorf("read migrations: %w", err)
	}

	m, err := migrate.NewWithSourceInstance("iofs", src, dsn)
	if err != nil {
		return Result{}, fmt.Errorf("open migrator: %w", err)
	}
	defer func() { _, _ = m.Close() }()

	current, dirty, err := m.Version()
	switch {
	case errors.Is(err, migrate.ErrNilVersion):
	case err != nil:
		return Result{}, fmt.Errorf("read schema version: %w", err)
	case !dirty && current > latest:
		return Result{Outcome: SchemaAhead, Version: current, Latest: latest}, nil
	}

	outcome := Migrated
	switch err := m.Up(); {
	case errors.Is(err, migrate.ErrNoChange):
		outcome = UpToDate
	case err != nil:
		return Result{}, fmt.Errorf("apply migrations: %w", err)
	}

	version, _, err := m.Version()
	if err != nil {
		return Result{}, fmt.Errorf("read schema version: %w", err)
	}
	return Result{Outcome: outcome, Version: version, Latest: latest}, nil
}

func latestVersion(src source.Driver) (uint, error) {
	v, err := src.First()
	if err != nil {
		return 0, err
	}

	for {
		next, err := src.Next(v)
		if errors.Is(err, os.ErrNotExist) {
			return v, nil
		}
		if err != nil {
			return 0, err
		}
		v = next
	}
}
