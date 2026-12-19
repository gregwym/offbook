package service

import (
	"context"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

type classificationAccount struct {
	ID          int64
	AccountType string
	Institution string
	Currency    string
}

type accountHistoryRecord struct {
	ID              int64
	Date            string
	Merchant        string
	TransactionName string
	Bank            string
	Direction       string
	Category        string
	Source          string
	Correction      bool
	// tokens is the lower-case relevance set derived from the sanitized text,
	// computed once per history row rather than once per candidate group.
	tokens map[string]bool
}

type accountHistorySnapshot struct {
	records []accountHistoryRecord
}

func loadClassificationAccount(ctx context.Context, db *gorm.DB, uid, accountID int64) classificationAccount {
	out := classificationAccount{ID: accountID}
	if db == nil || uid <= 0 || accountID <= 0 {
		return out
	}
	account, err := repository.NewAccountRepository(db).GetByID(ctx, uid, accountID)
	if err != nil {
		return out
	}
	out.AccountType = sanitizeClassificationText(account.AccountType)
	out.Institution = sanitizeClassificationText(account.InstitutionSlug)
	asset, err := repository.NewAssetRepository(db).GetByID(ctx, account.PrimaryQuoteAssetID)
	if err == nil && asset != nil {
		out.Currency = sanitizeClassificationText(asset.Symbol)
	}
	return out
}

// bankCategoryCache keeps the latest source projection for one user within
// one request or claim. The main scan, organizer choices and history all read
// the same rows, so a single request must not project them again per page or
// per account. It is never shared across requests.
type bankCategoryCache struct {
	ctx    context.Context
	db     *gorm.DB
	uid    int64
	loaded map[int64]bool
	values map[int64]repository.BankCategory
}

func newBankCategoryCache(ctx context.Context, db *gorm.DB, uid int64) *bankCategoryCache {
	return &bankCategoryCache{ctx: ctx, db: db, uid: uid, loaded: map[int64]bool{}, values: map[int64]repository.BankCategory{}}
}

func (c *bankCategoryCache) load(ids []int64) (map[int64]repository.BankCategory, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var missing []int64
	seen := map[int64]bool{}
	for _, id := range ids {
		if id <= 0 || c.loaded[id] || seen[id] {
			continue
		}
		seen[id] = true
		missing = append(missing, id)
	}
	for start := 0; start < len(missing); start += 1000 {
		end := min(start+1000, len(missing))
		got, err := repository.BankCategories(c.ctx, c.db, c.uid, missing[start:end])
		if err != nil {
			return nil, err
		}
		for _, id := range missing[start:end] {
			c.loaded[id] = true
		}
		for id, bc := range got {
			c.values[id] = bc
		}
	}
	// Return only the requested projection so each caller keeps the same
	// row set it would have received from a direct query.
	out := make(map[int64]repository.BankCategory, len(ids))
	for _, id := range ids {
		if bc, ok := c.values[id]; ok {
			out[id] = bc
		}
	}
	return out, nil
}

// loadAccountHistory reads only this account's live categorized history. It
// is called once per account batch and filtered by each candidate's own date
// before rendering, so a chronological replay never sees future rows or rows
// from another account.
func loadAccountHistory(ctx context.Context, db *gorm.DB, uid, accountID int64, until time.Time, bankCache *bankCategoryCache) accountHistorySnapshot {
	var out accountHistorySnapshot
	if db == nil || uid <= 0 || accountID <= 0 {
		return out
	}
	var rows []model.Transaction
	q := db.WithContext(ctx).
		Where("user_id = ? AND account_id = ? AND deleted_at IS NULL AND category_id IS NOT NULL AND kind IN ?", uid, accountID, []string{model.KindFlow, model.KindTradeLeg}).
		Where("hidden_at IS NULL")
	if !until.IsZero() {
		q = q.Where("transaction_date <= ?", until.UTC().Format(time.DateOnly))
	}
	if err := q.Order("transaction_date DESC, id DESC").Limit(500).Find(&rows).Error; err != nil || len(rows) == 0 {
		return out
	}
	var cats []model.Category
	if err := db.WithContext(ctx).Where("(user_id IS NULL OR user_id = ?) AND deleted_at IS NULL", uid).Find(&cats).Error; err != nil {
		return out
	}
	byID := make(map[int64]model.Category, len(cats))
	for _, c := range cats {
		byID[c.ID] = c
	}
	var plaidIDs []int64
	for i := range rows {
		if rows[i].Source == "plaid" {
			plaidIDs = append(plaidIDs, rows[i].ID)
		}
	}
	if bankCache == nil {
		bankCache = newBankCategoryCache(ctx, db, uid)
	}
	bank, _ := bankCache.load(plaidIDs)
	ids := make([]int64, 0, len(rows))
	for i := range rows {
		ids = append(ids, rows[i].ID)
	}
	corrections := make(map[int64]bool)
	if len(ids) > 0 {
		var corrected []int64
		_ = db.WithContext(ctx).Raw(`
			SELECT DISTINCT c.transaction_id
			FROM rule_apply_changes c
			JOIN rule_apply_runs r ON r.id = c.run_id
			JOIN transactions t ON t.id = c.transaction_id AND t.user_id = r.user_id AND t.deleted_at IS NULL
			WHERE r.user_id = ? AND r.scope = 'auto' AND r.undone_at IS NULL
			  AND c.transaction_id IN ? AND t.categorization_method = 'manual'
			  AND c.prev_category_id IS DISTINCT FROM t.category_id`, uid, ids).Scan(&corrected).Error
		for _, id := range corrected {
			corrections[id] = true
		}
	}
	for i := range rows {
		t := &rows[i]
		cat, ok := byID[value(t.CategoryID)]
		if !ok || cat.IsReconciliationCategory() || strings.EqualFold(cat.Slug, "transfer") {
			continue
		}
		method := strings.ToLower(value(t.CategorizationMethod))
		source := ""
		switch method {
		case "manual", "":
			source = "user"
		case "rule":
			source = "rule"
		case "history":
			source = "history"
		case "ai":
			source = "prediction"
		default:
			// A bank default is coarse evidence, not an approved confirmation
			// or a model prediction, so it is not used as a history example.
			continue
		}
		merchant := ""
		if t.MerchantName != nil {
			merchant = sanitizeClassificationText(*t.MerchantName)
		}
		name := transactionClassificationName(t)
		rec := accountHistoryRecord{
			ID: t.ID, Date: t.TransactionDate.UTC().Format(time.DateOnly),
			Merchant: merchant, TransactionName: name,
			Bank:      sanitizeClassificationText(bank[t.ID].Detailed),
			Direction: categorization.AmountSignCredit, Category: cat.Name,
			Source: source, Correction: corrections[t.ID],
		}
		if t.Amount.IsNegative() {
			rec.Direction = categorization.AmountSignDebit
		}
		rec.tokens = historyTokens(rec.Merchant, rec.TransactionName, rec.Bank)
		out.records = append(out.records, rec)
	}
	return out
}

func historyTokens(parts ...string) map[string]bool {
	out := map[string]bool{}
	for _, part := range parts {
		for _, token := range strings.FieldsFunc(strings.ToLower(part), func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < '0' || r > '9')
		}) {
			if len(token) >= 3 {
				out[token] = true
			}
		}
	}
	return out
}

func overlapCount(a, b map[string]bool) int {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	n := 0
	for k := range a {
		if b[k] {
			n++
		}
	}
	return n
}

func candidateHistory(snapshot accountHistorySnapshot, g *pattern, includePredictions bool) ([]categorization.ChoiceHistory, []categorization.HistoryExample) {
	if len(snapshot.records) == 0 || g == nil || len(g.rows) == 0 {
		return nil, nil
	}
	earliest := &g.rows[0].before
	for i := range g.rows[1:] {
		t := &g.rows[i+1].before
		day, min := t.TransactionDate.Format(time.DateOnly), earliest.TransactionDate.Format(time.DateOnly)
		if day < min || day == min && t.ID < earliest.ID {
			earliest = t
		}
	}
	cutoffDay, cutoffID := earliest.TransactionDate.UTC().Format(time.DateOnly), earliest.ID
	merchant := ""
	if earliest.MerchantName != nil {
		merchant = sanitizeClassificationText(*earliest.MerchantName)
	}
	txName := transactionClassificationName(earliest)
	bankText := sanitizeClassificationText(g.bank.Detailed + " " + g.bank.Primary + " " + g.bank.Kind + " " + g.bank.Subtype)
	targetTokens := historyTokens(merchant, txName, bankText)
	if len(targetTokens) == 0 && strings.TrimSpace(merchant) == "" {
		return nil, nil
	}
	var related []accountHistoryRecord
	detail := sanitizeClassificationText(g.bank.Detailed)
	for _, rec := range snapshot.records {
		if rec.Date > cutoffDay || rec.Date == cutoffDay && rec.ID >= cutoffID {
			continue
		}
		if rec.Source == "prediction" && !includePredictions {
			continue
		}
		sameMerchant := merchant != "" && strings.EqualFold(merchant, rec.Merchant)
		sameName := txName != "" && strings.EqualFold(txName, rec.TransactionName)
		sameBank := g.bank.Detailed != "" && strings.EqualFold(detail, rec.Bank)
		if sameMerchant || sameName || sameBank || overlapCount(targetTokens, rec.tokens) >= 2 {
			related = append(related, rec)
		}
	}
	if len(related) == 0 {
		return nil, nil
	}
	type statKey struct{ category, direction, source string }
	stats := map[statKey]*categorization.ChoiceHistory{}
	correction := map[statKey]bool{}
	for _, rec := range related {
		k := statKey{rec.Category, rec.Direction, rec.Source}
		s := stats[k]
		if s == nil {
			s = &categorization.ChoiceHistory{Category: rec.Category, Direction: rec.Direction, Source: rec.Source}
			stats[k] = s
		}
		s.Count++
		if rec.Correction {
			correction[k] = true
		}
	}
	keys := make([]statKey, 0, len(stats))
	for k := range stats {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := stats[keys[i]], stats[keys[j]]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.Category != b.Category {
			return a.Category < b.Category
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		return a.Direction < b.Direction
	})
	// Keep at most three related categories while preserving every direction
	// and source count for those categories.
	categories := []string{}
	for _, k := range keys {
		if !slicesContains(categories, k.category) {
			categories = append(categories, k.category)
		}
		if len(categories) == 3 {
			break
		}
	}
	var history []categorization.ChoiceHistory
	for _, k := range keys {
		if !slicesContains(categories, k.category) {
			continue
		}
		s := *stats[k]
		s.Correction = correction[k]
		history = append(history, s)
	}
	top := categories[0]
	examples := make([]categorization.HistoryExample, 0, 4)
	for i := range related {
		rec := &related[i]
		relation := "negative"
		if rec.Category == top {
			relation = "positive"
		}
		if rec.Correction {
			relation = "correction"
		}
		examples = append(examples, categorization.HistoryExample{
			Relation: relation, MerchantName: rec.Merchant, TransactionName: rec.TransactionName,
			Category: rec.Category, Direction: rec.Direction, Source: rec.Source, Correction: rec.Correction,
		})
		if len(examples) == 4 {
			break
		}
	}
	return history, examples
}

func slicesContains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
