package repository

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/merchant"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// csvActivityJoin gives a CSV row the activity it was imported as, as a.activity.
const csvActivityJoin = ` LEFT JOIN LATERAL (
	SELECT COALESCE(NULLIF(s.original, '')::jsonb->>'activity', '') AS activity FROM source_records s
	WHERE s.transaction_id = t.id AND s.user_id = t.user_id AND s.source = 'csv' AND s.outcome = 'booked'
	ORDER BY s.id LIMIT 1) a ON TRUE `

func csvNameText(description, activity string, debit bool) string {
	return merchant.CSVNameText(description, ingestion.NormalizeActivityChoice(activity), debit)
}

// CSVDisplayGroup is one distinct CSV template and direction waiting for a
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
// separate cache table. Non-CSV rows are left untouched. The cache row holds
// the same resolved name that search matches: the model answer once one is
// saved, or the trustworthy local short name until then. A row whose cache
// entry has not been materialized yet computes the same local name on read.
func AttachCSVDisplayNames(ctx context.Context, db *gorm.DB, uid int64, rows []model.Transaction) error {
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
		Activity      string
	}
	var stored []cacheRow
	if err := db.WithContext(ctx).Raw(`SELECT t.id AS transaction_id, d.display_name, a.activity
		FROM transactions t LEFT JOIN csv_display_names d ON d.user_id = t.user_id AND d.transaction_id = t.id`+csvActivityJoin+`
		WHERE t.user_id = ? AND t.id IN ?`, uid, ids).Scan(&stored).Error; err != nil {
		return err
	}
	byTx := make(map[int64]cacheRow, len(stored))
	for _, c := range stored {
		byTx[c.TransactionID] = c
	}
	keys := make([]string, 0, len(eligible))
	texts := make(map[int]string, len(eligible))
	rowKeys := make(map[int]string, len(eligible))
	for _, i := range eligible {
		t := &rows[i]
		debit := t.Amount.IsNegative()
		texts[i] = csvNameText(*t.Description, byTx[t.ID].Activity, debit)
		rowKeys[i] = merchant.CSVDisplayKey(texts[i], debit)
		keys = append(keys, rowKeys[i])
	}
	type named struct {
		InputKey    string
		DisplayName string
	}
	var names []named
	if err := db.WithContext(ctx).Raw(`SELECT DISTINCT ON (input_key) input_key, display_name
		FROM csv_display_names
		WHERE user_id = ? AND input_key IN ? AND btrim(display_name) <> ''
		ORDER BY input_key, (ai_name IS NOT NULL) DESC, id`, uid, keys).Scan(&names).Error; err != nil {
		return err
	}
	byKey := make(map[string]string, len(names))
	for _, n := range names {
		byKey[n.InputKey] = n.DisplayName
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
			name = strings.TrimSpace(byKey[key])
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
	return t != nil && t.Source == "csv" && t.Kind == model.KindFlow &&
		t.Description != nil && strings.TrimSpace(*t.Description) != ""
}

// DeleteCSVDisplayName drops the cached name of one transaction, used when
// its description changes so the cache can be derived again.
func DeleteCSVDisplayName(ctx context.Context, db *gorm.DB, uid, transactionID int64) error {
	return db.WithContext(ctx).Where("user_id = ? AND transaction_id = ?", uid, transactionID).
		Delete(&model.CSVDisplayName{}).Error
}

// EnsureCSVDisplayNames keeps one cache row per live CSV flow and copies a
// successful model answer to identical templates of the same user. It also
// stores the local short name for rows the model has not answered, so reads
// and search use one materialized display name. It never asks the model.
// Running it again changes nothing that is already in place.
func EnsureCSVDisplayNames(ctx context.Context, db *gorm.DB) (int64, error) {
	return ensureCSVDisplayNames(ctx, db, 0, false)
}

// EnsureCSVDisplayNamesForUser materializes missing cache rows for one user.
// Search calls it before filtering, so a name visible on a freshly imported
// or re-imported row is searchable before the next background pass runs.
func EnsureCSVDisplayNamesForUser(ctx context.Context, db *gorm.DB, uid int64) (int64, error) {
	if uid <= 0 {
		return 0, nil
	}
	return ensureCSVDisplayNames(ctx, db, uid, true)
}

func ensureCSVDisplayNames(ctx context.Context, db *gorm.DB, uid int64, missingOnly bool) (int64, error) {
	var total int64
	afterID := int64(0)
	for {
		type txRow struct {
			TXID        int64
			UserID      int64
			Description string
			Activity    string
			Amount      string
			CacheID     *int64
			CacheKey    *string
			CacheName   *string
			CacheAiName *string
		}
		var rows []txRow
		query := `
			SELECT t.id AS tx_id, t.user_id, t.description, a.activity, t.amount::text AS amount,
			       d.id AS cache_id, d.input_key AS cache_key, d.display_name AS cache_name, d.ai_name AS cache_ai_name
			FROM transactions t
			LEFT JOIN csv_display_names d ON d.user_id = t.user_id AND d.transaction_id = t.id` + csvActivityJoin + `
			WHERE t.id > ? AND t.source = 'csv' AND t.kind = 'flow' AND t.deleted_at IS NULL
			  AND t.description IS NOT NULL AND btrim(t.description) <> ''`
		args := []any{afterID}
		if uid > 0 {
			query += ` AND t.user_id = ?`
			args = append(args, uid)
		}
		if missingOnly {
			query += ` AND d.id IS NULL`
		}
		query += ` ORDER BY t.id LIMIT 500`
		if err := db.WithContext(ctx).Raw(query, args...).Scan(&rows).Error; err != nil {
			return total, err
		}
		if len(rows) == 0 {
			return total, nil
		}
		type desired struct {
			row   txRow
			key   string
			input string
			local string
		}
		wanted := make([]desired, 0, len(rows))
		keys := make([]string, 0, len(rows))
		for _, r := range rows {
			debit := strings.HasPrefix(strings.TrimSpace(r.Amount), "-")
			text := csvNameText(r.Description, r.Activity, debit)
			key := merchant.CSVDisplayKey(text, debit)
			wanted = append(wanted, desired{row: r, key: key, input: merchant.CSVDisplayInput(text), local: merchant.LocalCSVDisplayName(text)})
			keys = append(keys, key)
		}
		type templateKey struct {
			userID int64
			key    string
		}
		// Find model answers that identical templates of this user already have.
		userIDs := make([]int64, 0, len(wanted))
		for _, w := range wanted {
			userIDs = append(userIDs, w.row.UserID)
		}
		var owned []struct {
			UserID       int64
			InputKey     string
			ResolvedName string
		}
		if err := db.WithContext(ctx).Raw(`SELECT DISTINCT ON (user_id, input_key) user_id, input_key, ai_name AS resolved_name
			FROM csv_display_names
			WHERE user_id IN ? AND input_key IN ? AND ai_name IS NOT NULL AND btrim(ai_name) <> ''
			ORDER BY user_id, input_key, id`, userIDs, keys).
			Scan(&owned).Error; err != nil {
			return total, err
		}
		success := make(map[templateKey]string, len(owned))
		for _, o := range owned {
			success[templateKey{o.UserID, o.InputKey}] = o.ResolvedName
		}
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			now := time.Now().UTC()
			for _, w := range wanted {
				r := w.row
				old := ""
				if r.CacheAiName != nil {
					old = strings.TrimSpace(*r.CacheAiName)
				}
				reuse := success[templateKey{r.UserID, w.key}]
				if !merchant.KeepsCSVName(w.input, reuse) {
					reuse = ""
				}
				display := w.local
				var ai any
				if reuse != "" {
					display = reuse
					ai = reuse
				}
				switch {
				case r.CacheID == nil:
					res := tx.Exec(`INSERT INTO csv_display_names
						(user_id, transaction_id, input_key, display_name, ai_name, attempts, created_at, updated_at)
						VALUES (?, ?, ?, ?, ?, 0, ?, ?)
						ON CONFLICT (user_id, transaction_id) DO NOTHING`,
						r.UserID, r.TXID, w.key, display, ai, now, now)
					if res.Error != nil {
						return res.Error
					}
					total += res.RowsAffected
				case r.CacheKey == nil || *r.CacheKey != w.key || old != "" && !merchant.KeepsCSVName(w.input, old):
					// The cleaning or the checks became better: ask again, but
					// show the old name until the new answer is there.
					if reuse == "" && old != "" {
						display = old
					}
					res := tx.Exec(`UPDATE csv_display_names
						SET input_key = ?, display_name = ?, ai_name = ?, attempts = 0, retry_after = NULL, updated_at = ?
						WHERE id = ?`, w.key, display, ai, now, *r.CacheID)
					if res.Error != nil {
						return res.Error
					}
					total += res.RowsAffected
				case old == "":
					switch {
					case reuse != "":
						res := tx.Exec(`UPDATE csv_display_names
							SET display_name = ?, ai_name = ?, retry_after = NULL, updated_at = ?
							WHERE id = ? AND (ai_name IS NULL OR btrim(ai_name) = '')`,
							reuse, reuse, now, *r.CacheID)
						if res.Error != nil {
							return res.Error
						}
						total += res.RowsAffected
					case (r.CacheName == nil || strings.TrimSpace(*r.CacheName) == "") && w.local != "":
						res := tx.Exec(`UPDATE csv_display_names
							SET display_name = ?, updated_at = ?
							WHERE id = ? AND (ai_name IS NULL OR btrim(ai_name) = '')`,
							w.local, now, *r.CacheID)
						if res.Error != nil {
							return res.Error
						}
						total += res.RowsAffected
					}
				case r.CacheName == nil || strings.TrimSpace(*r.CacheName) == "":
					res := tx.Exec(`UPDATE csv_display_names SET display_name = ai_name, updated_at = ? WHERE id = ?`,
						now, *r.CacheID)
					if res.Error != nil {
						return res.Error
					}
					total += res.RowsAffected
				}
			}
			return nil
		})
		if err != nil {
			return total, err
		}
		afterID = rows[len(rows)-1].TXID
	}
}

// DueCSVDisplayGroups returns unresolved template groups whose retry time
// has passed, oldest first, outside hidden accounts. A row with a local display name still waits for
// the model until ai_name holds its answer.
func DueCSVDisplayGroups(ctx context.Context, db *gorm.DB, now time.Time, limit int) ([]CSVDisplayGroup, error) {
	if limit <= 0 {
		limit = 20
	}
	var rows []struct {
		UserID      int64
		InputKey    string
		Description string
		Activity    string
		Debit       bool
	}
	err := db.WithContext(ctx).Raw(`
		SELECT d.user_id, d.input_key,
		       (ARRAY_AGG(t.description ORDER BY d.id))[1] AS description,
		       (ARRAY_AGG(a.activity ORDER BY d.id))[1] AS activity,
		       BOOL_AND(t.amount < 0) AS debit
		FROM csv_display_names d
		JOIN transactions t ON t.id = d.transaction_id AND t.user_id = d.user_id`+csvActivityJoin+`
		WHERE t.source = 'csv' AND t.kind = 'flow' AND t.deleted_at IS NULL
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
		out[i] = CSVDisplayGroup{UserID: r.UserID, InputKey: r.InputKey, Description: csvNameText(r.Description, r.Activity, r.Debit), Debit: r.Debit}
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
