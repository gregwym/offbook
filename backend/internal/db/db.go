package db

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func Open(databaseURL string) (*gorm.DB, error) {
	if databaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is empty")
	}

	gormDB, err := gorm.Open(postgres.Open(withJITOff(databaseURL)), &gorm.Config{
		SkipDefaultTransaction: true,
		Logger:                 valueFreeLog{logger.Default},
	})
	if err != nil {
		return nil, fmt.Errorf("gorm open: %w", err)
	}
	return gormDB, nil
}

var jitDSN = regexp.MustCompile(`(?i)(^|\s)jit\s*=\s*('(?:[^']|'')*'|\S+)`)

// withJITOff adds jit=off to the connection parameters, keeping every other
// parameter and replacing an existing jit setting. The app's own connection
// does not pay for JIT compiling each large report query; migrations and
// backups use their own connections.
func withJITOff(databaseURL string) string {
	if u, err := url.Parse(databaseURL); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		q := u.Query()
		q.Set("jit", "off")
		u.RawQuery = q.Encode()
		return u.String()
	}
	if jitDSN.MatchString(databaseURL) {
		return jitDSN.ReplaceAllString(databaseURL, "${1}jit=off")
	}
	if strings.TrimSpace(databaseURL) == "" {
		return databaseURL
	}
	return databaseURL + " jit=off"
}

// valueFreeLog logs slow and failed statements without the values in them. The
// values are the owner's records, and a log is easy to share.
type valueFreeLog struct {
	logger.Interface
}

func (l valueFreeLog) LogMode(level logger.LogLevel) logger.Interface {
	return valueFreeLog{l.Interface.LogMode(level)}
}

// ParamsFilter leaves the placeholders in the logged statement.
func (l valueFreeLog) ParamsFilter(_ context.Context, sql string, _ ...any) (string, []any) {
	return sql, nil
}

// Scan logs through gorm's own recorder, which has its own filter.
func init() { logger.RecorderParamsFilter = valueFreeLog{}.ParamsFilter }

func (l valueFreeLog) Trace(ctx context.Context, begin time.Time, query func() (string, int64), err error) {
	l.Interface.Trace(ctx, begin, query, WithoutValues(err))
}

// WithoutValues names an error without the record values it may quote.
// PostgreSQL and its driver quote the value they refuse.
func WithoutValues(err error) error {
	if pg, ok := errors.AsType[*pgconn.PgError](err); ok {
		return fmt.Errorf("SQLSTATE %s %s", pg.Code, pg.ConstraintName)
	}
	for _, known := range []error{nil, gorm.ErrRecordNotFound, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, known) {
			return known
		}
	}
	return fmt.Errorf("%T", err)
}

func Ping(ctx context.Context, g *gorm.DB) error {
	sqlDB, err := g.DB()
	if err != nil {
		return err
	}
	return sqlDB.PingContext(ctx)
}

func Close(g *gorm.DB) error {
	sqlDB, err := g.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}
