package repository

import (
	"cmp"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/lib/pq"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/merchant"
	"github.com/gregwym/offbook/backend/internal/model"
)

// csvEarned is the category of an entry in an investment or crypto account, from
// which merchant.CSVNameText tells what the money was.
const csvEarned = `COALESCE((SELECT c.slug FROM categories c JOIN accounts a ON a.id = t.account_id
	WHERE c.id = t.category_id AND a.account_type IN ('investment', 'crypto')), '')`

// The sources whose entries carry a bank's own text (ADR 0058). The model names
// only what came from a file. An entry from a bank connection is cleaned here
// and never sent, and one typed by hand stays as it was typed.
const (
	fileSources  = `('csv', 'pdf', 'photo')`
	namedSources = `('csv', 'pdf', 'photo', 'plaid')`
)

// payeeName is the name lists, search and reports show for transaction tx, or
// NULL. It needs payeeNameJoin and, for names that are not stored yet,
// storeNames. Reports group and filter by it.
func payeeName(tx string) string {
	return `COALESCE(NULLIF(` + tx + `.merchant_name, ''), NULLIF(payee.display_name, ''), NULLIF(` +
		tx + `.description_clean, ''), ` + tx + `.description)`
}

// reportPayee is payeeName for a report line, which always has a name.
func reportPayee(tx string) string { return `COALESCE(` + payeeName(tx) + `, 'Unknown')` }

func payeeNameJoin(tx string) string {
	return ` LEFT JOIN csv_display_names payee ON payee.user_id = ` + tx + `.user_id AND payee.transaction_id = ` + tx + `.id `
}

// CSVDisplayGroup is one distinct template and direction waiting for a
// readable name. Rows in a group share one model question.
type CSVDisplayGroup struct {
	UserID   int64
	InputKey string
	// Description is the text to name: merchant.CSVNameText.
	Description string
	Debit       bool
}

func (g CSVDisplayGroup) Direction() string {
	if g.Debit {
		return "debit"
	}
	return "credit"
}

// AttachCSVDisplayNames fills CSVDisplayName on transaction rows from the
// separate cache table. Rows typed by hand are left untouched. The cache row holds
// the same resolved name that search matches: the model answer once one is
// saved, or the trustworthy local short name until then. A row whose cache
// entry has not been materialized yet computes the same local name on read.
func AttachCSVDisplayNames(ctx context.Context, db *gorm.DB, rows []model.Transaction) error {
	if len(rows) == 0 {
		return nil
	}
	eligible := make([]int, 0, len(rows))
	ids := make([]int64, 0, len(rows))
	for i := range rows {
		if csvDisplayEligible(&rows[i]) {
			eligible = append(eligible, i)
			ids = append(ids, rows[i].ID)
		}
	}
	if len(eligible) == 0 {
		return nil
	}
	type cacheRow struct {
		TransactionID int64
		DisplayName   string
		Earned        string
	}
	var stored []cacheRow
	if err := db.WithContext(ctx).Raw(`SELECT t.id AS transaction_id, d.display_name, `+csvEarned+` AS earned
		FROM transactions t LEFT JOIN csv_display_names d ON d.user_id = t.user_id AND d.transaction_id = t.id
		WHERE t.id IN ?`, ids).Scan(&stored).Error; err != nil {
		return err
	}
	byTx := make(map[int64]cacheRow, len(stored))
	for _, c := range stored {
		byTx[c.TransactionID] = c
	}
	keys := make([]string, 0, len(eligible))
	users := make([]int64, 0, len(eligible))
	texts := make(map[int]string, len(eligible))
	rowKeys := make(map[int]string, len(eligible))
	for _, i := range eligible {
		t := &rows[i]
		debit := t.Amount.IsNegative()
		texts[i] = merchant.CSVNameText(*t.Description, byTx[t.ID].Earned, debit)
		rowKeys[i] = merchant.CSVDisplayKey(texts[i], debit)
		keys = append(keys, rowKeys[i])
		users = append(users, t.UserID)
	}
	type template struct {
		user int64
		key  string
	}
	type named struct {
		UserID      int64
		InputKey    string
		DisplayName string
	}
	var names []named
	if err := db.WithContext(ctx).Raw(`SELECT DISTINCT ON (user_id, input_key) user_id, input_key, display_name
		FROM csv_display_names
		WHERE (user_id, input_key) IN (SELECT * FROM unnest(?::bigint[], ?::text[])) AND btrim(display_name) <> ''
		ORDER BY user_id, input_key, (ai_name IS NOT NULL) DESC, id`, pq.Array(users), pq.Array(keys)).Scan(&names).Error; err != nil {
		return err
	}
	byKey := make(map[template]string, len(names))
	for _, n := range names {
		byKey[template{n.UserID, n.InputKey}] = n.DisplayName
	}
	for _, i := range eligible {
		t := &rows[i]
		key := rowKeys[i]
		name := ""
		// An edit of the description or direction drops the cache row, so a
		// row that is there names this transaction, whatever its key.
		if c, ok := byTx[t.ID]; ok {
			name = strings.TrimSpace(c.DisplayName)
		}
		if name == "" {
			name = strings.TrimSpace(byKey[template{t.UserID, key}])
		}
		if name == "" {
			name = merchant.LocalCSVDisplayName(texts[i])
		}
		if name != "" {
			rows[i].CSVDisplayName = &name
		}
	}
	return nil
}

func csvDisplayEligible(t *model.Transaction) bool {
	return t != nil && strings.Contains(namedSources, "'"+t.Source+"'") && t.Kind == model.KindFlow &&
		t.Description != nil && strings.TrimSpace(*t.Description) != ""
}

// DeleteCSVDisplayName drops the cached name of one transaction, used when
// its description changes so the cache can be derived again.
func DeleteCSVDisplayName(ctx context.Context, db *gorm.DB, uid, transactionID int64) error {
	return db.WithContext(ctx).Where("user_id = ? AND transaction_id = ?", uid, transactionID).
		Delete(&model.CSVDisplayName{}).Error
}

// EnsureCSVDisplayNames keeps one cache row per live entry with a bank's text
// and copies a successful model answer to identical templates of the same user.
// It also stores the local short name for rows the model has not answered, so
// reads, search and reports use one materialized display name. It never asks the
// model. Running it again changes nothing that is already in place.
func EnsureCSVDisplayNames(ctx context.Context, db *gorm.DB) (int64, error) {
	return ensureCSVDisplayNames(ctx, db, "TRUE")
}

// storeNames stores the names these accounts' entries are still missing. Search
// and reports call it first, so that they read the name the list shows for an
// entry that arrived after the last background pass.
func storeNames(ctx context.Context, db *gorm.DB, accounts AccountSet) error {
	condition, value := accounts.where("t.user_id", "t.account_id")
	_, err := ensureCSVDisplayNames(ctx, db, "d.id IS NULL AND "+condition, value)
	return err
}

// namedRow is an entry with a bank's text and what the cache holds for it.
type namedRow struct {
	TxID          int64
	UserID        int64
	Description   string
	Earned        string
	Debit         bool
	FromFile      bool
	CacheID       *int64
	CacheKey      string
	CacheName     string
	CacheAiName   *string
	key, template string
}

// resolve works out the cache entry a row should have. answer is the model's
// name for its template, if there is one. fresh means the model is to be asked
// again.
func (r *namedRow) resolve(answer string) (name string, ai *string, fresh bool) {
	text := merchant.CSVNameText(r.Description, r.Earned, r.Debit)
	old := ""
	if r.CacheAiName != nil {
		old = strings.TrimSpace(*r.CacheAiName)
	}
	shown := strings.TrimSpace(r.CacheName)
	fresh = r.CacheKey != r.key || old != "" && !merchant.KeepsCSVName(r.template, old)
	switch {
	case !fresh && old != "":
		return cmp.Or(shown, old), r.CacheAiName, false
	case merchant.KeepsCSVName(r.template, answer) && answer != "":
		return answer, &answer, fresh
	case fresh && old != "" && r.FromFile:
		// The cleaning, the checks or the category changed: ask again, but show
		// the old name until the new answer is there. What the money was goes
		// into it at once.
		return merchant.CSVNameText(old, r.Earned, r.Debit), nil, true
	case fresh:
		return merchant.LocalCSVDisplayName(text), nil, true
	}
	return cmp.Or(shown, merchant.LocalCSVDisplayName(text)), nil, false
}

func ensureCSVDisplayNames(ctx context.Context, db *gorm.DB, which string, args ...any) (int64, error) {
	var total int64
	afterID := int64(0)
	for {
		var rows []namedRow
		if err := db.WithContext(ctx).Raw(`
			SELECT t.id AS tx_id, t.user_id, t.description, `+csvEarned+` AS earned, t.amount < 0 AS debit, t.source IN `+fileSources+` AS from_file,
			       d.id AS cache_id, COALESCE(d.input_key, '') AS cache_key, COALESCE(d.display_name, '') AS cache_name, d.ai_name AS cache_ai_name
			FROM transactions t
			LEFT JOIN csv_display_names d ON d.user_id = t.user_id AND d.transaction_id = t.id
			WHERE t.id > ? AND t.source IN `+namedSources+` AND t.kind = 'flow' AND t.deleted_at IS NULL
			  AND t.description IS NOT NULL AND btrim(t.description) <> '' AND `+which+`
			ORDER BY t.id LIMIT 500`, append([]any{afterID}, args...)...).Scan(&rows).Error; err != nil {
			return total, err
		}
		if len(rows) == 0 {
			return total, nil
		}
		afterID = rows[len(rows)-1].TxID
		n, err := saveNames(ctx, db, rows)
		total += n
		if err != nil {
			return total, err
		}
	}
}

// saveNames brings the cache entries of one page of rows up to date with one
// read and at most two writes.
func saveNames(ctx context.Context, db *gorm.DB, rows []namedRow) (int64, error) {
	users, keys := make([]int64, len(rows)), make([]string, len(rows))
	for i := range rows {
		r := &rows[i]
		text := merchant.CSVNameText(r.Description, r.Earned, r.Debit)
		r.key, r.template = merchant.CSVDisplayKey(text, r.Debit), merchant.CSVDisplayInput(text)
		users[i], keys[i] = r.UserID, r.key
	}
	// Model answers that identical templates of this user already have.
	type template struct {
		user int64
		key  string
	}
	var owned []struct {
		UserID           int64
		InputKey, AiName string
	}
	if err := db.WithContext(ctx).Raw(`SELECT DISTINCT ON (user_id, input_key) user_id, input_key, btrim(ai_name) AS ai_name
		FROM csv_display_names
		WHERE user_id IN ? AND input_key IN ? AND btrim(ai_name) <> ''
		ORDER BY user_id, input_key, id`, users, keys).Scan(&owned).Error; err != nil {
		return 0, err
	}
	answers := make(map[template]string, len(owned))
	for _, o := range owned {
		answers[template{o.UserID, o.InputKey}] = o.AiName
	}
	var added []model.CSVDisplayName
	type change struct {
		ID    int64   `json:"id"`
		Key   string  `json:"input_key"`
		Name  string  `json:"display_name"`
		AI    *string `json:"ai_name"`
		Was   *string `json:"was"`
		Fresh bool    `json:"fresh"`
	}
	var changed []change
	for i := range rows {
		r := &rows[i]
		name, ai, fresh := r.resolve(answers[template{r.UserID, r.key}])
		switch {
		case r.CacheID == nil:
			added = append(added, model.CSVDisplayName{UserID: r.UserID, TransactionID: r.TxID, InputKey: r.key, DisplayName: name, AIName: ai})
		case fresh || name != r.CacheName || (ai == nil) != (r.CacheAiName == nil):
			changed = append(changed, change{*r.CacheID, r.key, name, ai, r.CacheAiName, fresh})
		}
	}
	var total int64
	if len(added) > 0 {
		res := db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&added)
		if res.Error != nil {
			return total, res.Error
		}
		total += res.RowsAffected
	}
	if len(changed) > 0 {
		values, err := json.Marshal(changed)
		if err != nil {
			return total, err
		}
		// An answer saved since the read wins.
		res := db.WithContext(ctx).Exec(`UPDATE csv_display_names d
			SET input_key = v.input_key, display_name = v.display_name, ai_name = v.ai_name, updated_at = now(),
			    attempts = CASE WHEN v.fresh THEN 0 ELSE d.attempts END,
			    retry_after = CASE WHEN v.fresh OR v.ai_name IS NOT NULL THEN NULL ELSE d.retry_after END
			FROM jsonb_to_recordset(?::jsonb) AS v(id bigint, input_key text, display_name text, ai_name text, was text, fresh boolean)
			WHERE d.id = v.id AND d.ai_name IS NOT DISTINCT FROM v.was`, string(values))
		if res.Error != nil {
			return total, res.Error
		}
		total += res.RowsAffected
	}
	return total, nil
}

// DueCSVDisplayGroups returns unresolved template groups whose retry time
// has passed, oldest first, outside hidden accounts and only from files. A row
// with a local display name still waits for the model until ai_name holds its
// answer.
func DueCSVDisplayGroups(ctx context.Context, db *gorm.DB, now time.Time, limit int) ([]CSVDisplayGroup, error) {
	if limit <= 0 {
		limit = 20
	}
	var rows []struct {
		UserID      int64
		InputKey    string
		Description string
		Earned      string
		Debit       bool
	}
	err := db.WithContext(ctx).Raw(`
		SELECT d.user_id, d.input_key,
		       (ARRAY_AGG(t.description ORDER BY d.id))[1] AS description,
		       (ARRAY_AGG(`+csvEarned+` ORDER BY d.id))[1] AS earned,
		       BOOL_AND(t.amount < 0) AS debit
		FROM csv_display_names d
		JOIN transactions t ON t.id = d.transaction_id AND t.user_id = d.user_id
		WHERE t.source IN `+fileSources+` AND t.kind = 'flow' AND t.deleted_at IS NULL
		  AND `+Shown("t.account_id")+`
		  AND t.description IS NOT NULL AND btrim(t.description) <> ''
		  AND (d.ai_name IS NULL OR btrim(d.ai_name) = '')
		GROUP BY d.user_id, d.input_key
		HAVING MAX(d.retry_after) IS NULL OR MAX(d.retry_after) <= ?
		ORDER BY MIN(d.id)
		LIMIT ?`, now, limit).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]CSVDisplayGroup, len(rows))
	for i, r := range rows {
		out[i] = CSVDisplayGroup{UserID: r.UserID, InputKey: r.InputKey, Description: merchant.CSVNameText(r.Description, r.Earned, r.Debit), Debit: r.Debit}
	}
	return out, nil
}

// CSVNamesInUse lists the names the model gave this user's templates, the most
// used first, so that the next request writes the same payee the same way.
func CSVNamesInUse(ctx context.Context, db *gorm.DB, uid int64, limit int) ([]string, error) {
	var names []string
	err := db.WithContext(ctx).Raw(`SELECT ai_name FROM csv_display_names d JOIN transactions t ON t.id = d.transaction_id
		WHERE d.user_id = ? AND btrim(ai_name) <> '' AND `+Shown("t.account_id")+`
		GROUP BY ai_name ORDER BY count(*) DESC, ai_name LIMIT ?`, uid, limit).Scan(&names).Error
	return names, err
}

// SaveCSVDisplayName stores one successful answer for every unresolved row of
// the same user and template.
func SaveCSVDisplayName(ctx context.Context, db *gorm.DB, uid int64, inputKey, name string) error {
	return db.WithContext(ctx).Exec(`UPDATE csv_display_names
		SET ai_name = ?, display_name = ?, retry_after = NULL, updated_at = ?
		WHERE user_id = ? AND input_key = ? AND (ai_name IS NULL OR btrim(ai_name) = '')`,
		name, name, time.Now().UTC(), uid, inputKey).Error
}

// RetryCSVDisplayName backs off a template that could not be answered.
func RetryCSVDisplayName(ctx context.Context, db *gorm.DB, uid int64, inputKey string, after time.Time) error {
	return db.WithContext(ctx).Exec(`UPDATE csv_display_names
		SET attempts = attempts + 1, retry_after = ?, updated_at = ?
		WHERE user_id = ? AND input_key = ? AND (ai_name IS NULL OR btrim(ai_name) = '')`,
		after, time.Now().UTC(), uid, inputKey).Error
}

// RecordCSVDisplayCall records one request for the shared daily budget.
func RecordCSVDisplayCall(ctx context.Context, db *gorm.DB, at time.Time) error {
	return db.WithContext(ctx).Create(&model.CSVDisplayNameCall{CalledAt: at}).Error
}
