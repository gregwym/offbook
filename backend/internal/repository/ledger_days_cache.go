package repository

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// ledgerDayRow is one entry of the `began` lookup: the day a row counts from
// and, for one piece of a split opening, the amount that counts on that day.
type ledgerDayRow struct {
	ID         int64
	CountsFrom time.Time
	Amount     decimal.NullDecimal
	// Split marks the units that a stock split added to an opening.
	Split bool
}

// ledgerDaysKey is the context key that carries one request's ledger-day memo.
type ledgerDaysKey struct{}

// WithLedgerDays returns a context whose ledger-day work is computed once per
// account scope and reused by every report read in the request. A second call
// on a context that already carries a memo returns it unchanged.
func WithLedgerDays(ctx context.Context) context.Context {
	if c, ok := ctx.Value(ledgerDaysKey{}).(*ledgerDaysCache); ok && c != nil {
		return ctx
	}
	return context.WithValue(ctx, ledgerDaysKey{}, &ledgerDaysCache{
		entries:  map[string]ledgerDayEntry{},
		accounts: map[int64]ledgerAccount{},
	})
}

func ledgerDaysCacheFrom(ctx context.Context) *ledgerDaysCache {
	c, _ := ctx.Value(ledgerDaysKey{}).(*ledgerDaysCache)
	return c
}

// ledgerAccount is the owner and visibility of one account named by id.
type ledgerAccount struct {
	UserID int64
	Active bool
}

// ledgerUserPolicy is what one person's scope includes: every active account
// the person owns, plus hidden accounts only when the scope names them (or
// asks for hidden accounts too).
type ledgerUserPolicy struct {
	all      bool
	inactive map[int64]bool
}

type ledgerDayEntry struct {
	join string
	err  error
}

type ledgerDaysCache struct {
	mu       sync.Mutex
	entries  map[string]ledgerDayEntry
	accounts map[int64]ledgerAccount
}

// resolve turns account sets into a canonical policy key and the sets that
// compute it. Active accounts of a person behave the same whichever subset of
// their accounts a report names, so they share one memo entry; hidden accounts
// are only included when the scope names them explicitly or asks for hidden
// accounts, so a personal read never picks up a hidden account's dates and a
// partial read never widens the personal one.
func (c *ledgerDaysCache) resolve(ctx context.Context, db *gorm.DB, sets []AccountSet) (string, []AccountSet, error) {
	var ids []int64
	for _, set := range sets {
		if set.owner == 0 && len(set.ids) != 0 {
			ids = append(ids, set.ids...)
		}
	}
	if len(ids) > 0 {
		if err := c.loadAccounts(ctx, db, ids); err != nil {
			return "", nil, err
		}
	}
	policies := map[int64]*ledgerUserPolicy{}
	ensure := func(userID int64) *ledgerUserPolicy {
		p, ok := policies[userID]
		if !ok {
			p = &ledgerUserPolicy{inactive: map[int64]bool{}}
			policies[userID] = p
		}
		return p
	}
	for _, set := range sets {
		switch {
		case set.owner != 0:
			p := ensure(set.owner)
			if set.withHidden {
				p.all = true
			}
		case len(set.ids) != 0:
			for _, id := range set.ids {
				c.mu.Lock()
				info := c.accounts[id]
				c.mu.Unlock()
				if info.UserID == 0 {
					continue
				}
				p := ensure(info.UserID)
				if !info.Active {
					p.inactive[id] = true
				}
			}
		}
	}
	users := make([]int64, 0, len(policies))
	for user := range policies {
		users = append(users, user)
	}
	sort.Slice(users, func(i, j int) bool { return users[i] < users[j] })
	var keyParts []string
	var calc []AccountSet
	for _, user := range users {
		p := policies[user]
		if p.all {
			keyParts = append(keyParts, fmt.Sprintf("%d:all", user))
			calc = append(calc, AccountSet{owner: user, withHidden: true})
			continue
		}
		mode := "active"
		if len(p.inactive) > 0 {
			ids := make([]string, 0, len(p.inactive))
			for id := range p.inactive {
				ids = append(ids, fmt.Sprint(id))
			}
			sort.Strings(ids)
			mode += "+" + strings.Join(ids, ",")
		}
		keyParts = append(keyParts, fmt.Sprintf("%d:%s", user, mode))
		calc = append(calc, AccountSet{owner: user})
		if len(p.inactive) > 0 {
			ids := make([]int64, 0, len(p.inactive))
			for id := range p.inactive {
				ids = append(ids, id)
			}
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			calc = append(calc, AccountSet{ids: ids})
		}
	}
	return strings.Join(keyParts, "|"), calc, nil
}

func (c *ledgerDaysCache) loadAccounts(ctx context.Context, db *gorm.DB, ids []int64) error {
	var missing []int64
	c.mu.Lock()
	seen := map[int64]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if _, ok := c.accounts[id]; !ok {
			missing = append(missing, id)
		}
	}
	c.mu.Unlock()
	if len(missing) == 0 {
		return nil
	}
	var rows []struct {
		ID       int64
		UserID   int64
		IsActive bool
	}
	if err := db.WithContext(ctx).Raw(`SELECT id, user_id, is_active FROM accounts WHERE id IN ?`, missing).Scan(&rows).Error; err != nil {
		return err
	}
	c.mu.Lock()
	for _, id := range missing {
		// Remember absent ids too so they are not queried again.
		c.accounts[id] = ledgerAccount{}
	}
	for _, row := range rows {
		c.accounts[row.ID] = ledgerAccount{UserID: row.UserID, Active: row.IsActive}
	}
	c.mu.Unlock()
	return nil
}

// ledgerDaysJoin returns the SQL join over rows already fetched into `rows`.
func ledgerDaysJoin(rows []ledgerDayRow) string {
	var b strings.Builder
	b.WriteString("LEFT JOIN (VALUES ")
	if len(rows) == 0 {
		b.WriteString("(NULL::bigint, NULL::date, NULL::numeric, FALSE)")
	} else {
		for i, row := range rows {
			if i > 0 {
				b.WriteByte(',')
			}
			amount := "NULL::numeric"
			if row.Amount.Valid {
				amount = "'" + row.Amount.Decimal.String() + "'::numeric"
			}
			fmt.Fprintf(&b, "(%d::bigint, DATE '%s', %s, %t)", row.ID, row.CountsFrom.UTC().Format(time.DateOnly), amount, row.Split)
		}
	}
	b.WriteString(") AS began(id, counts_from, amount, split) ON began.id = t.id")
	return b.String()
}

// computeLedgerDays runs the rule once for an account scope: the opening and
// split dates, the split cash-opening pieces of rule A, and the units of
// openings that a stock split added.
func computeLedgerDays(ctx context.Context, db *gorm.DB, sets []AccountSet) ([]ledgerDayRow, error) {
	pieces, excluded, err := ruleAPieces(ctx, db, sets...)
	if err != nil {
		return nil, err
	}
	var rows []ledgerDayRow
	err = db.WithContext(ctx).Raw(`
		SELECT id, counts_from, NULL::numeric AS amount FROM (` + openingDaysSQL(excluded) + `) opening_days
		UNION ALL
		SELECT id, counts_from, NULL::numeric AS amount FROM (` + splitDaysSQL + `) split_days
	`).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	splitPieces, err := openingSplitPieces(ctx, db, rows, sets)
	if err != nil {
		return nil, err
	}
	rows = slices.DeleteFunc(rows, func(row ledgerDayRow) bool {
		return slices.ContainsFunc(splitPieces, func(p openingPiece) bool { return p.ID == row.ID })
	})
	for _, p := range append(pieces, splitPieces...) {
		rows = append(rows, ledgerDayRow{ID: p.ID, CountsFrom: p.Day, Amount: decimal.NewNullDecimal(p.Amount), Split: p.Split})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return rows, nil
}

func (c *ledgerDaysCache) join(ctx context.Context, db *gorm.DB, sets []AccountSet) (string, error) {
	key, calc, err := c.resolve(ctx, db, sets)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.entries[key]; ok {
		return entry.join, entry.err
	}
	rows, err := computeLedgerDays(ctx, db, calc)
	entry := ledgerDayEntry{err: err}
	if err == nil {
		entry.join = ledgerDaysJoin(rows)
	}
	c.entries[key] = entry
	return entry.join, entry.err
}
