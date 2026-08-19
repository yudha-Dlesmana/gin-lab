package infra

import (
	"context"
	"errors"
	"fmt"
	"gin-boilerplate/internal/config"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/uptrace/opentelemetry-go-extra/otelgorm"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func NewPostgres(ctx context.Context, c config.PostgresConfig) (*gorm.DB, error) {
	db, err := gorm.Open(
		postgres.Open(c.DSN()),
		&gorm.Config{
			Logger: gormLogger{
				level:         logger.Warn,
				slowThreshold: 200 * time.Millisecond,
			},
		},
	)
	if err != nil {
		return nil, err
	}

	if err := db.Use(otelgorm.NewPlugin(
		otelgorm.WithDBName(c.Name),
		otelgorm.WithoutQueryVariables(),
		otelgorm.WithoutMetrics(),
	)); err != nil {
		return nil, err
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(c.MaxOpenConnections)
	sqlDB.SetMaxIdleConns(c.MaxIdleConnections)
	sqlDB.SetConnMaxLifetime(c.ConnectionMaxLifeTime)

	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}

	return db, nil
}

type txKey struct{}

type Tx struct {
	db *gorm.DB
}

func NewTx(db *gorm.DB) Tx {
	return Tx{db: db}
}

func (t Tx) Run(ctx context.Context, fn func(context.Context) error) error {
	return t.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(context.WithValue(ctx, txKey{}, tx))
	})
}

func Conn(ctx context.Context, fallback *gorm.DB) *gorm.DB {
	if tx, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return tx.WithContext(ctx)
	}
	return fallback.WithContext(ctx)
}

type gormLogger struct {
	level         logger.LogLevel
	slowThreshold time.Duration
}

var (
	_ logger.Interface  = gormLogger{}
	_ gorm.ParamsFilter = gormLogger{}
)

var placeholder = regexp.MustCompile(`\$(\d+)\$`)

func (l gormLogger) LogMode(level logger.LogLevel) logger.Interface {
	l.level = level

	return l
}

func (l gormLogger) Info(ctx context.Context, msg string, args ...any) {
	if l.level >= logger.Info {
		slog.InfoContext(ctx, fmt.Sprintf(msg, args...), slog.String("component", "gorm"))
	}
}

func (l gormLogger) Warn(ctx context.Context, msg string, args ...any) {
	if l.level >= logger.Warn {
		slog.WarnContext(ctx, fmt.Sprintf(msg, args...), slog.String("component", "gorm"))

	}
}

func (l gormLogger) Error(ctx context.Context, msg string, args ...any) {
	if l.level >= logger.Error {
		slog.ErrorContext(ctx, fmt.Sprintf(msg, args...), slog.String("component", "gorm"))
	}
}

func (l gormLogger) Trace(
	ctx context.Context,
	begin time.Time,
	fc func() (sql string, rowsAffected int64),
	err error,
) {
	if l.level <= logger.Silent {
		return
	}

	elapsed := time.Since(begin)
	sql, rows := fc()

	attrs := []any{
		slog.String("component", "gorm"),
		slog.String("sql", placeholder.ReplaceAllString(sql, "$$$1")),
		slog.String("elapsed", elapsed.String()),
		slog.Int64("rows", rows),
	}

	switch {
	case err != nil && !expected(err):
		slog.ErrorContext(ctx, "query failed",
			append(attrs, slog.String("error", err.Error()))...)

	case err != nil:
		slog.DebugContext(ctx, "query rejected",
			append(attrs, slog.String("error", err.Error()))...)

	case l.slowThreshold > 0 && elapsed > l.slowThreshold:
		slog.WarnContext(ctx, "slow query", attrs...)

	case l.level >= logger.Info:
		slog.DebugContext(ctx, "query", attrs...)
	}
}

func (gormLogger) ParamsFilter(_ context.Context, sql string, _ ...any) (string, []any) {
	return sql, nil
}

func expected(err error) bool {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return strings.HasPrefix(pgErr.Code, "23")
	}

	return false
}
