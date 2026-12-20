package plaid

import (
	"context"
	"sync"
	"time"

	"github.com/gregwym/offbook/backend/internal/repository"
)

// CategoryMapper resolves a Plaid PFC (primary, detailed) pair to a local
// categories.id. Loaded from plaid_category_map with its shared-catalog
// generation; callers MUST treat the resolved id as a default that user choice
// overrides. An admin merge/delete bumps the generation and the next lookup
// refreshes the table, so a long-running sync never reuses a stale mapping.
//
// Lookup is O(1) on a composite string key. A nil receiver is treated as
// "no mapping configured" so the service can be wired in degraded mode
// without panicking (e.g., when DB is unreachable at startup).
type CategoryMapper struct {
	mu    sync.RWMutex
	repo  repository.PlaidCategoryMapRepository
	table map[string]int64
	gen   uint64
}

// NewCategoryMapper loads all rows from the repo and builds the in-memory
// lookup. Returns an empty (but non-nil) mapper if the table is empty so
// callers don't need a separate nil check.
func NewCategoryMapper(ctx context.Context, repo repository.PlaidCategoryMapRepository) (*CategoryMapper, error) {
	m := &CategoryMapper{repo: repo}
	if err := m.reload(ctx); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *CategoryMapper) reload(ctx context.Context) error {
	rows, err := m.repo.LoadAll(ctx)
	if err != nil {
		return err
	}
	table := make(map[string]int64, len(rows))
	for _, r := range rows {
		table[pfcKey(r.PlaidPrimary, r.PlaidDetailed)] = r.CategoryID
	}
	m.mu.Lock()
	m.table = table
	m.gen = repository.CategoryCatalogGeneration()
	m.mu.Unlock()
	return nil
}

// MapPlaidCategory returns the local category_id for a Plaid PFC pair.
// ok=false when the pair isn't mapped — caller should leave category_id NULL.
func (m *CategoryMapper) MapPlaidCategory(primary, detailed string) (int64, bool) {
	if m == nil || primary == "" || detailed == "" {
		return 0, false
	}
	if m.repo != nil {
		gen := repository.CategoryCatalogGeneration()
		m.mu.RLock()
		stale := m.gen != gen
		m.mu.RUnlock()
		if stale {
			// A failed reload keeps serving the previous map; the next lookup
			// retries. Final category writes are still validated by the FK.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = m.reload(ctx)
			cancel()
		}
	}
	m.mu.RLock()
	id, ok := m.table[pfcKey(primary, detailed)]
	m.mu.RUnlock()
	return id, ok
}

// Size reports how many mappings are loaded. Useful for /health-style
// surfaces and for tests that want to assert the seed actually loaded.
func (m *CategoryMapper) Size() int {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.table)
}

func pfcKey(primary, detailed string) string {
	return primary + "|" + detailed
}

// CategorizationMethodPlaidDefault is the value written into
// transactions.categorization_method when the Plaid PFC mapper assigned
// a default category. The other documented value is "manual" (user
// picked the category). Both are documented in docs/ARCHITECTURE.md.
const CategorizationMethodPlaidDefault = "plaid_default"
