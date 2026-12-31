package testutil

import (
	"context"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm/logger"
)

// SQLRecorder keeps every statement GORM sends through it. Attach it as the
// logger of the DB a test measures, reset it before the request, then read
// the statements that request issued.
type SQLRecorder struct {
	mu      sync.Mutex
	queries []string
}

func NewSQLRecorder() *SQLRecorder { return &SQLRecorder{} }

func (r *SQLRecorder) Reset() {
	r.mu.Lock()
	r.queries = nil
	r.mu.Unlock()
}

// Statements returns a copy of the statements recorded since the last Reset.
func (r *SQLRecorder) Statements() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.queries...)
}

// Count returns how many statements were recorded since the last Reset.
func (r *SQLRecorder) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.queries)
}

// Matching counts the statements that contain every part.
func (r *SQLRecorder) Matching(parts ...string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, stmt := range r.queries {
		ok := true
		for _, part := range parts {
			if !strings.Contains(stmt, part) {
				ok = false
				break
			}
		}
		if ok {
			n++
		}
	}
	return n
}

func (r *SQLRecorder) LogMode(logger.LogLevel) logger.Interface { return r }
func (r *SQLRecorder) Info(context.Context, string, ...any)     {}
func (r *SQLRecorder) Warn(context.Context, string, ...any)     {}
func (r *SQLRecorder) Error(context.Context, string, ...any)    {}
func (r *SQLRecorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	r.mu.Lock()
	r.queries = append(r.queries, sql)
	r.mu.Unlock()
}
