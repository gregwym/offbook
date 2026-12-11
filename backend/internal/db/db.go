package db

import (
	"context"
	"fmt"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/gregwym/offbook/backend/internal/logging"
)

func Open(databaseURL string) (*gorm.DB, error) {
	if databaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is empty")
	}

	gormDB, err := gorm.Open(postgres.Open(databaseURL), &gorm.Config{
		SkipDefaultTransaction: true,
		Logger:                 privateTrace{logger.Default},
	})
	if err != nil {
		return nil, fmt.Errorf("gorm open: %w", err)
	}
	return gormDB, nil
}

type privateTrace struct {
	logger.Interface
}

func (l privateTrace) LogMode(level logger.LogLevel) logger.Interface {
	return privateTrace{l.Interface.LogMode(level)}
}

func (l privateTrace) Trace(ctx context.Context, begin time.Time, query func() (string, int64), err error) {
	if !logging.PrivateLogs(ctx) {
		l.Interface.Trace(ctx, begin, query, err)
	}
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
