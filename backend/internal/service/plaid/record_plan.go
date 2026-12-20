package plaid

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// Tables, fields and references are closed sets. Never project a whole row
// into a response or a receipt, even for records owned by the caller.
type recordSpec struct{ required, optional, update, audit string }

func (s recordSpec) create() string { return strings.TrimSpace(s.required + " " + s.optional) }

var recordSpecs = map[string]recordSpec{
	"accounts":                {"name institution_slug account_type", "", "name is_active", ""},
	"transactions":            {"account_id amount transaction_date", "category_id", "amount transaction_date category_id", "asset_id categorization_method categorization_rule_id deleted_by"},
	"categories":              {"name", "parent_id", "name", ""},
	"categorization_rules":    {"pattern match_type", "category_id account_id hide_matches mark_reviewed", "pattern match_type category_id account_id hide_matches mark_reviewed is_active", ""},
	"budgets":                 {"amount category_id period", "rollover", "category_id amount rollover is_active", ""},
	"savings_goals":           {"name target_amount", "target_date account_id", "name target_amount target_date account_id", "current_amount"},
	"plaid_transaction_links": {"", "", "confirmed_new", "account_link_id date amount"},
}

type RecordEdit struct {
	Table  string            `json:"table"`
	Action string            `json:"action" jsonschema:"create, update or delete. Only retired unresolved Plaid draft decisions support confirmed_new edits."`
	ID     int64             `json:"id,omitempty"`
	Fields map[string]string `json:"fields,omitempty" jsonschema:"Exact strings including dates, decimals, positive IDs and booleans. Empty string clears an optional reference or target_date."`
}
type RecordState struct {
	Values  map[string]*string `json:"values"`
	Version string             `json:"version"`
	Limits  map[string]string  `json:"limits,omitempty"`
}
type recordEffects struct {
	AssetID    int64    `json:"asset_id"`
	CategoryID *int64   `json:"category_id"`
	RuleID     *int64   `json:"rule_id"`
	Merchant   *string  `json:"merchant,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Hidden     bool     `json:"hidden"`
	Reviewed   bool     `json:"reviewed"`
}

func effects(t *model.Transaction) *recordEffects {
	return &recordEffects{AssetID: t.AssetID, CategoryID: t.CategoryID, RuleID: t.CategorizationRuleID, Merchant: t.MerchantName, Tags: t.Tags, Hidden: t.HiddenAt != nil, Reviewed: t.ReviewedAt != nil}
}

type RecordChange struct {
	Effects *recordEffects `json:"creation_effects,omitempty"`
	Table   string         `json:"table"`
	ID      int64          `json:"id"`
	Before  *RecordState   `json:"before,omitempty"`
	After   *RecordState   `json:"after,omitempty"`
}
type RecordPlan struct {
	Changes []RecordChange `json:"changes"`
	Digest  string         `json:"digest"`
}
type RecordRequest struct {
	Edits  []RecordEdit `json:"edits,omitempty"`
	UndoOf int64        `json:"undo_of,omitempty"`
}
type RecordOrder struct {
	RecordRequest
	OperationID string `json:"operation_id"`
	Digest      string `json:"digest"`
}

func (s recordSpec) columns(table string) []string {
	fields := strings.Fields(s.create() + " " + s.update + " " + s.audit)
	if table != "plaid_transaction_links" {
		fields = append(fields, "deleted_at")
	}
	slices.Sort(fields)
	return slices.Compact(fields)
}

// A preview is a read-only snapshot. Acquire row locks only inside Record.
type recordAccess struct{ lock, share string }

var inspectRecords = recordAccess{}
var commitRecords = recordAccess{" FOR UPDATE", " FOR SHARE"}

func (access recordAccess) state(tx *gorm.DB, user int64, table string, id int64, deleted bool) (*RecordState, error) {
	spec, ok := recordSpecs[table]
	if !ok || id <= 0 {
		return nil, ErrCorrectionSelection
	}
	fields := spec.columns(table)
	var pairs []string
	for _, f := range fields {
		pairs = append(pairs, "'"+f+"',r."+f+"::text")
	}
	condition := "r.id=? AND r.user_id=?"
	args := []any{id, user}
	if table == "plaid_transaction_links" {
		condition += ` AND r.transaction_id IS NULL AND r.canonical_id IS NULL AND EXISTS
    (SELECT 1 FROM plaid_account_links a JOIN plaid_items i ON i.id=a.plaid_item_id AND i.user_id=a.user_id
     WHERE a.id=r.account_link_id AND a.user_id=r.user_id AND a.retired AND i.deleted_at IS NOT NULL` + access.share + ")"
	} else if !deleted {
		condition += " AND r.deleted_at IS NULL"
	}
	if table == "transactions" {
		condition += " AND r.kind='flow' AND NOT r.is_transfer AND r.transfer_pair_id IS NULL AND NOT r.pending AND NOT EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id=r.id)"
	}
	if table == "categories" {
		// Shared catalog: every user may read a live shared category, but
		// maintenance edits still require an administrator below.
		condition = "r.id=?"
		args = []any{id}
		if !deleted {
			condition += " AND r.deleted_at IS NULL"
		}
	}
	var row struct {
		Body    string
		Version string
	}
	result := tx.Raw("SELECT jsonb_build_object("+strings.Join(pairs, ",")+")::text AS body, encode(sha256(convert_to(to_jsonb(r)::text,'UTF8')),'hex') AS version FROM "+table+" r WHERE "+condition+access.lock, args...).Scan(&row)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, ErrCorrectionSelection
	}
	state := &RecordState{Version: row.Version}
	if err := json.Unmarshal([]byte(row.Body), &state.Values); err != nil {
		return nil, err
	}
	if table == "budgets" {
		var limits []struct{ Day, Amount string }
		if err := tx.Raw("SELECT effective_from::text AS day,amount::text AS amount FROM budget_amounts WHERE budget_id=?"+access.lock, id).Scan(&limits).Error; err != nil {
			return nil, err
		}
		for _, l := range limits {
			if state.Limits == nil {
				state.Limits = map[string]string{}
			}
			state.Limits[l.Day] = l.Amount
		}
	}
	return state, nil
}

func (s *CorrectionReceipts) ReadRecord(ctx context.Context, user int64, table string, id int64) (any, error) {
	spec, ok := recordSpecs[table]
	if !ok {
		return nil, ErrCorrectionSelection
	}
	if id == 0 {
		return map[string]any{"required_on_create": strings.Fields(spec.required), "create": strings.Fields(spec.create()), "update": strings.Fields(spec.update), "delete": spec.required != ""}, nil
	}
	return inspectRecords.state(s.db.WithContext(logging.WithPrivateLogs(ctx)), user, table, id, false)
}

func (access recordAccess) checkField(tx *gorm.DB, user int64, key, val string) error {
	switch key {
	case "account_id", "category_id", "parent_id":
		id, err := strconv.ParseInt(val, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != val {
			return ErrCorrectionSelection
		}
		query := "SELECT id FROM categories WHERE id=? AND deleted_at IS NULL"
		args := []any{id}
		if key == "account_id" {
			query = "SELECT id FROM accounts WHERE id=? AND user_id=? AND deleted_at IS NULL"
			args = []any{id, user}
		}
		if key == "parent_id" {
			query += " AND parent_id IS NULL"
		}
		result := tx.Exec(query+access.share, args...)
		if result.Error != nil || result.RowsAffected != 1 {
			return ErrCorrectionSelection
		}
	case "amount", "target_amount":
		d, err := decimal.NewFromString(val)
		if err != nil || d.IsZero() || !fitsLedgerAmount(d) {
			return ErrCorrectionSelection
		}
	case "transaction_date", "target_date":
		if _, err := time.Parse(time.DateOnly, val); err != nil {
			return ErrCorrectionSelection
		}
	case "confirmed_new", "is_active", "rollover", "hide_matches", "mark_reviewed":
		if val != "true" && val != "false" {
			return ErrCorrectionSelection
		}
	default:
		if val == "" || strings.TrimSpace(val) != val {
			return ErrCorrectionSelection
		}
	}
	return nil
}

func (access recordAccess) planEdit(tx *gorm.DB, user int64, e RecordEdit) (RecordChange, error) {
	ch := RecordChange{Table: e.Table, ID: e.ID}
	spec, ok := recordSpecs[e.Table]
	if !ok {
		return ch, ErrCorrectionSelection
	}
	fields := spec.update
	after := &RecordState{Values: map[string]*string{}}
	switch e.Action {
	case "create":
		if e.ID != 0 || spec.required == "" {
			return ch, ErrCorrectionSelection
		}
		if e.Table == "categories" {
			if err := requireCategoryMaintenance(tx, user); err != nil {
				return ch, err
			}
		}
		fields = spec.create()
	case "update", "delete":
		before, err := access.state(tx, user, e.Table, e.ID, false)
		if err != nil {
			return ch, err
		}
		ch.Before = before
		if e.Action == "delete" {
			if len(e.Fields) != 0 || spec.required == "" {
				return ch, ErrCorrectionSelection
			}
			if e.Table == "categories" {
				if err := requireCategoryMaintenance(tx, user); err != nil {
					return ch, err
				}
			}
			return ch, canRemove(tx, user, ch)
		}
		if e.Table == "categories" {
			if err := requireCategoryMaintenance(tx, user); err != nil {
				return ch, err
			}
		}
		after.Values = maps.Clone(before.Values)
	default:
		return ch, ErrCorrectionSelection
	}
	if len(e.Fields) == 0 {
		return ch, ErrCorrectionSelection
	}
	for k, v := range e.Fields {
		if !slices.Contains(strings.Fields(fields), k) {
			return ch, ErrCorrectionSelection
		}
		optional := k == "target_date" || k == "account_id" || (k == "category_id" && e.Table != "budgets")
		if v == "" && e.Action == "update" && optional {
			after.Values[k] = nil
			continue
		}
		if err := access.checkField(tx, user, k, v); err != nil {
			return ch, err
		}
		after.Values[k] = &v
	}
	if e.Action == "create" {
		for _, k := range strings.Fields(spec.required) {
			if after.Values[k] == nil {
				return ch, ErrCorrectionSelection
			}
		}
	}
	if e.Table == "budgets" || e.Table == "savings_goals" {
		for _, k := range []string{"amount", "target_amount"} {
			if strings.HasPrefix(e.Fields[k], "-") {
				return ch, ErrCorrectionSelection
			}
		}
	}
	if e.Table == "transactions" && e.Action == "create" {
		flow, err := recordTransactions(tx).PrepareCreate(tx.Statement.Context, user, e.flow())
		if err != nil {
			return ch, err
		}
		ch.Effects = effects(flow)
	}
	ch.After = after
	return ch, nil
}

func requireCategoryMaintenance(tx *gorm.DB, user int64) error {
	var ok bool
	if err := tx.Raw("SELECT COALESCE((SELECT is_admin FROM users WHERE id=? AND deleted_at IS NULL), FALSE)", user).Scan(&ok).Error; err != nil || !ok {
		return ErrCorrectionSelection
	}
	return nil
}

func canRemove(tx *gorm.DB, user int64, ch RecordChange) error {
	if ch.Table == "categories" {
		var slug string
		if err := tx.Raw("SELECT slug FROM categories WHERE id=? AND deleted_at IS NULL", ch.ID).Scan(&slug).Error; err != nil {
			return err
		}
		c := model.Category{Slug: slug}
		if c.IsRoleCategory() {
			return ErrCorrectionConflict
		}
		usage, err := repository.NewCategoryRepository(tx).GlobalUsage(tx.Statement.Context, ch.ID)
		if err != nil || usage != (repository.CategoryUsage{}) {
			return ErrCorrectionConflict
		}
	}
	return nil
}

func (ch RecordChange) valid() bool {
	spec, ok := recordSpecs[ch.Table]
	if !ok || ch.ID <= 0 || ch.After == nil || ch.Effects != nil {
		return false
	}
	columns := spec.columns(ch.Table)
	for _, state := range []*RecordState{ch.Before, ch.After} {
		if state == nil {
			continue
		}
		if len(state.Values) != len(columns) || len(state.Version) != 64 || ch.Table != "budgets" && len(state.Limits) != 0 {
			return false
		}
		for field := range state.Values {
			if !slices.Contains(columns, field) {
				return false
			}
		}
	}
	return true
}

func recordHash(v any) [32]byte {
	raw, _ := json.Marshal(v)
	return sha256.Sum256(raw)
}

func (access recordAccess) plan(tx *gorm.DB, user int64, in RecordRequest) (RecordPlan, error) {
	var plan RecordPlan
	if (in.UndoOf > 0) == (len(in.Edits) > 0) || in.UndoOf < 0 {
		return plan, ErrCorrectionSelection
	}
	if in.UndoOf > 0 {
		row, err := findReceipt(tx, user, "", in.UndoOf)
		if err != nil || row.UndoOf != nil || row.UndoneBy != nil {
			return plan, ErrCorrectionConflict
		}
		for i := len(row.Changes) - 1; i >= 0; i-- {
			c := row.Changes[i]
			if c.Action != "record" || c.Record == nil {
				return plan, ErrCorrectionConflict
			}
			ch := *c.Record
			if ch.Table == "categories" {
				if err := requireCategoryMaintenance(tx, user); err != nil {
					return plan, err
				}
			}
			current, err := access.state(tx, user, ch.Table, ch.ID, true)
			if err != nil || !reflect.DeepEqual(current, ch.After) {
				return plan, ErrCorrectionConflict
			}
			if ch.Before == nil {
				if ch.Table == "accounts" {
					var used bool
					if err := tx.Raw(`SELECT EXISTS(SELECT FROM transactions WHERE user_id=@u AND account_id=@a AND deleted_at IS NULL
      UNION ALL SELECT FROM savings_goals WHERE user_id=@u AND account_id=@a AND deleted_at IS NULL
      UNION ALL SELECT FROM categorization_rules WHERE user_id=@u AND account_id=@a AND deleted_at IS NULL
      UNION ALL SELECT FROM account_balance_observations WHERE user_id=@u AND account_id=@a
      UNION ALL SELECT FROM plaid_account_links WHERE user_id=@u AND account_id=@a)`, sql.Named("u", user), sql.Named("a", ch.ID)).Scan(&used).Error; err != nil || used {
						return plan, ErrCorrectionConflict
					}
				}
				if err := canRemove(tx, user, ch); err != nil {
					return plan, err
				}
			} else {
				if ch.Table == "categories" {
					name := ch.Before.Values["name"]
					if name == nil {
						return plan, ErrCorrectionConflict
					}
					var parentID *int64
					if raw := ch.Before.Values["parent_id"]; raw != nil {
						if v, err := strconv.ParseInt(*raw, 10, 64); err == nil && v > 0 {
							parentID = &v
						}
					}
					taken, err := repository.NewCategoryRepository(tx).NameTaken(tx.Statement.Context, parentID, *name, ch.ID)
					if err != nil || taken {
						return plan, ErrCorrectionConflict
					}
				}
				for _, k := range []string{"account_id", "category_id", "parent_id"} {
					if v := ch.Before.Values[k]; v != nil {
						if err := access.checkField(tx, user, k, *v); err != nil {
							return plan, err
						}
					}
				}
			}
			ch.Before, ch.After = ch.After, ch.Before
			plan.Changes = append(plan.Changes, ch)
		}
	} else {
		seen := map[string]bool{}
		for _, e := range in.Edits {
			key := e.Table + ":" + strconv.FormatInt(e.ID, 10)
			if seen[key] && e.ID != 0 {
				return plan, ErrCorrectionSelection
			}
			seen[key] = true
			ch, err := access.planEdit(tx, user, e)
			if err != nil {
				return plan, err
			}
			plan.Changes = append(plan.Changes, ch)
		}
	}
	// A row cannot point at a parent being removed by the same batch.
	for _, deleted := range plan.Changes {
		if deleted.After != nil || deleted.Table != "accounts" && deleted.Table != "categories" {
			continue
		}
		for _, ch := range plan.Changes {
			if ch.Table == deleted.Table && ch.ID == deleted.ID {
				continue
			}
			keys := []string{"account_id"}
			if deleted.Table == "categories" {
				keys = []string{"category_id", "parent_id"}
			}
			for _, state := range []*RecordState{ch.Before, ch.After} {
				if state == nil {
					continue
				}
				for _, key := range keys {
					if v := state.Values[key]; v != nil && *v == strconv.FormatInt(deleted.ID, 10) {
						return plan, ErrCorrectionSelection
					}
				}
			}
		}
	}
	digest := recordHash([]any{"records", user, in, plan.Changes})
	plan.Digest = hex.EncodeToString(digest[:])
	return plan, nil
}

func (s *CorrectionReceipts) PreviewRecords(ctx context.Context, user int64, in RecordRequest) (RecordPlan, error) {
	var out RecordPlan
	err := s.db.WithContext(logging.WithPrivateLogs(ctx)).Transaction(func(tx *gorm.DB) error {
		var err error
		out, err = inspectRecords.plan(tx, user, in)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return out, err
}

func (s *CorrectionReceipts) ApplyRecords(ctx context.Context, user int64, in RecordOrder) (CorrectionReceipt, error) {
	if strings.TrimSpace(in.OperationID) == "" || in.Digest == "" {
		return CorrectionReceipt{}, ErrCorrectionSelection
	}
	return s.Record(ctx, user, in.OperationID, recordHash(in), in.UndoOf, func(tx *gorm.DB) ([]CorrectionChange, error) {
		plan, err := commitRecords.plan(tx, user, in.RecordRequest)
		if err != nil || plan.Digest != in.Digest {
			return nil, ErrCorrectionConflict
		}
		changes := make([]CorrectionChange, 0, len(plan.Changes))
		for i, ch := range plan.Changes {
			if in.UndoOf > 0 {
				err = reverseRecord(tx, user, ch)
			} else {
				ch.ID, err = writeRecord(tx, user, in.Edits[i], ch.Effects)
				ch.Effects = nil
			}
			if err != nil {
				return nil, err
			}
			ch.After, err = commitRecords.state(tx, user, ch.Table, ch.ID, true)
			if err != nil {
				return nil, err
			}
			changes = append(changes, CorrectionChange{Action: "record", Record: &ch})
		}
		return changes, nil
	})
}
