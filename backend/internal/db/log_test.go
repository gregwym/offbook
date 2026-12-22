package db_test

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"gorm.io/gorm/logger"

	"github.com/gregwym/offbook/backend/internal/db"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestSQLLogsHaveNoValues(t *testing.T) {
	const private = "PRIVATE-9184"
	for name, config := range map[string]logger.Config{
		"every statement": {LogLevel: logger.Info},
		"a slow one":      {LogLevel: logger.Warn, SlowThreshold: 1},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			standard := logger.Default
			logger.Default = logger.New(log.New(&logs, "", 0), config)
			defer func() { logger.Default = standard }()
			g, err := db.Open(testutil.BaseDatabaseURL(t))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close(g) }()
			var out string
			if err := g.Raw("SELECT ?::text", private).Scan(&out).Error; err != nil || out != private {
				t.Fatal(out, err)
			}
			if g.Exec("SELECT ?::text::int", private).Error == nil || g.Exec("SELECT ?::int", private).Error == nil {
				t.Fatal("a refused value was accepted")
			}
			if !strings.Contains(logs.String(), "SELECT $1::text") || !strings.Contains(logs.String(), "22P02") {
				t.Errorf("the statement or its error code is missing:\n%s", &logs)
			}
			if strings.Contains(logs.String(), private) {
				t.Errorf("a value reached the log:\n%s", &logs)
			}
		})
	}
}
