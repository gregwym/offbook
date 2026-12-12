package plaid

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
)

// Temporary owner-only maintenance operation. No provider calls, client-supplied
// amounts or account discovery. Remove with the route after verification.
var ErrReplayChanged = errors.New("investment replay scope changed")

type ReplayRequest struct {
	Action   string    `json:"action" binding:"required,oneof=preview apply restore"`
	Batch    time.Time `json:"batch"`
	Revision string    `json:"revision"`
}

type ReplayReport struct {
	Batch       time.Time `json:"batch"`
	Revision    string    `json:"revision"`
	Transfers   []int64   `json:"transfers"`
	Adjustments []int64   `json:"adjustments"`
	Opening     int64     `json:"opening"`
}

type replayPlan struct {
	ReplayReport
	user, account, usd, unit, category int64
	opening, cash, delta               decimal.Decimal
}

func (s *SourceService) ReplayOnce(ctx context.Context, user, account int64, in ReplayRequest) (ReplayReport, error) {
	ctx = logging.WithPrivateLogs(ctx)
	preview := in.Action == "preview"
	if preview {
		in.Batch = time.Now().UTC().Truncate(time.Microsecond)
	}
	if in.Batch.IsZero() || (!preview && in.Action != "apply" && in.Action != "restore") {
		return ReplayReport{}, ErrReplayChanged
	}
	p := replayPlan{user: user, account: account}
	p.Batch = in.Batch.UTC()
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if !preview {
			if err := lockPlaidLedger(ctx, tx, user); err != nil {
				return err
			}
		}
		undo := in.Action == "restore"
		if err := p.build(tx, undo, !preview, s.replayScope); err != nil {
			return err
		}
		if preview {
			return nil
		}
		if p.Revision != in.Revision {
			return ErrReplayChanged
		}
		if err := p.write(tx, undo); err != nil {
			return err
		}
		// Reconstruct the opposite operation before committing. Its normalized
		// before-image must match the preview, including the position quantities.
		check := replayPlan{user: user, account: account}
		check.Batch = p.Batch
		if err := check.build(tx, !undo, false, s.replayScope); err != nil {
			return err
		}
		if check.Revision != in.Revision {
			return ErrReplayChanged
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: preview})
	return p.ReplayReport, err
}

func (p *replayPlan) build(tx *gorm.DB, undo, lock bool, approved string) error {
	ctx := tx.Statement.Context
	a, err := repository.NewAccountRepository(tx).GetByID(ctx, p.user, p.account)
	if err != nil {
		return err
	}
	if !a.IsActive || a.AccountType != "investment" || a.PlaidItemID == nil || a.PlaidAccountID == nil {
		return ErrReplayChanged
	}
	var itemID int64
	if err := tx.Model(&model.PlaidItem{}).Where("user_id=? AND plaid_item_id=? AND status='active' AND investment_transactions_enabled AND lower(institution_name)='coinbase'", p.user, *a.PlaidItemID).Pluck("id", &itemID).Error; err != nil {
		return err
	}
	quote, err := repository.NewAssetRepository(tx).GetByID(ctx, a.PrimaryQuoteAssetID)
	if err != nil {
		return err
	}
	if itemID == 0 || quote.Symbol != "USD" {
		return ErrReplayChanged
	}
	a.Currency = quote.Symbol
	p.usd = quote.ID
	if err := tx.Model(&model.Category{}).Where("slug='transfer' AND is_system AND user_id IS NULL").Pluck("id", &p.category).Error; err != nil {
		return err
	}
	if p.category == 0 {
		return ErrReplayChanged
	}
	scoped := func() *gorm.DB {
		q := tx.Where("account_id=? AND user_id=?", p.account, p.user).Order("id")
		if lock {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		return q
	}
	var ledger []model.Transaction
	q := scoped().Unscoped()
	if undo {
		q = q.Where("(deleted_at IS NULL OR (deleted_at=? AND deleted_by='sync'))", p.Batch)
	} else {
		q = q.Where("deleted_at IS NULL")
	}
	if err := q.Find(&ledger).Error; err != nil {
		return err
	}
	observations, err := repository.NewBalanceObservationRepository(tx).ListByAccount(ctx, p.user, p.account)
	if err != nil {
		return err
	}
	var positions []model.Position
	if err := scoped().Find(&positions).Error; err != nil {
		return err
	}
	receipts, err := p.repayments(tx, a, itemID, ledger, undo)
	if err != nil {
		return err
	}
	recon, err := repository.NewCategoryRepository(tx).ReconciliationID(ctx)
	if err != nil {
		return err
	}
	if err := p.offsets(ledger, observations, undo, recon); err != nil {
		return err
	}
	// A fresh preview proves the data is current, not that these rows were
	// approved. Pin the owner, local and provider accounts, and exact write set.
	slices.Sort(p.Transfers)
	scope, err := json.Marshal([]any{p.user, p.account, *a.PlaidAccountID, p.Opening, p.Transfers, p.Adjustments})
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(scope)) != approved {
		return ErrReplayChanged
	}
	var linked int64
	ids := append(slices.Clone(p.Transfers), p.Adjustments...)
	ids = append(ids, p.Opening)
	if err := tx.Raw(`SELECT (SELECT count(*) FROM transaction_splits WHERE user_id=? AND transaction_id IN ?)
 + (SELECT count(*) FROM transactions WHERE user_id=? AND transfer_pair_id IN ?)`, p.user, ids, p.user, ids).Scan(&linked).Error; err != nil {
		return err
	}
	if linked != 0 {
		return ErrReplayChanged
	}
	balances := map[int64]decimal.Decimal{}
	for _, row := range ledger {
		balances[row.AssetID] = balances[row.AssetID].Add(row.Amount)
	}
	var found int
	for i, pos := range positions {
		if pos.AssetID != p.usd && pos.AssetID != p.unit {
			continue
		}
		found++
		if undo && pos.AssetID == p.usd {
			pos.Quantity = pos.Quantity.Sub(p.delta)
		}
		if !pos.Quantity.Equal(balances[pos.AssetID]) {
			return ErrReplayChanged
		}
		positions[i] = pos
	}
	if found != 2 {
		return ErrReplayChanged
	}
	p.cash = balances[p.usd]
	// The only reversible fields have fixed original values or an exact
	// inverse. Include every other ledger field and original row version.
	raw, err := json.Marshal([]any{p.Batch, p.user, p.account, itemID, p.category, ledger, positions, observations, receipts, p.Transfers, p.Adjustments, p.Opening})
	if err != nil {
		return err
	}
	p.Revision = fmt.Sprintf("%x", sha256.Sum256(raw))
	return nil
}

func (p *replayPlan) repayments(tx *gorm.DB, a *model.Account, itemID int64, ledger []model.Transaction, undo bool) ([]string, error) {
	ctx := tx.Statement.Context
	var evidence []struct{ Flow, Card int64 }
	// Read the existing repayment evidence only. Never write the other account.
	err := tx.Raw(`SELECT t.id AS flow, c.id AS card FROM transactions t
 JOIN transactions c ON c.user_id=t.user_id AND c.amount=-t.amount AND c.transaction_date=t.transaction_date+1
 JOIN accounts a ON a.id=c.account_id AND a.user_id=t.user_id
 WHERE t.account_id=? AND t.user_id=? AND t.deleted_at IS NULL
 AND t.kind='flow' AND t.source='plaid' AND t.amount<0 AND a.plaid_item_id=? AND a.account_type='credit_card'
 AND a.deleted_at IS NULL AND c.deleted_at IS NULL AND c.asset_id=? AND c.category_id=? AND c.transfer_pair_id IS NULL
 AND NOT c.pending AND NOT c.is_transfer AND c.kind='flow' AND c.source='plaid'`,
		p.account, p.user, *a.PlaidItemID, p.usd, p.category).Scan(&evidence).Error
	if err != nil {
		return nil, err
	}
	matches := map[int64]int64{}
	cards := map[int64]bool{}
	for _, row := range evidence {
		if cards[row.Card] || matches[row.Flow] != 0 {
			return nil, ErrReplayChanged
		}
		matches[row.Flow] = row.Card
		cards[row.Card] = true
	}
	if len(matches) != 12 {
		return nil, ErrReplayChanged
	}
	byID := map[int64]*model.Transaction{}
	for i := range ledger {
		byID[ledger[i].ID] = &ledger[i]
	}
	sources, err := plaidsource.New(tx).Replay(ctx, p.user, p.account, "0001-01-01", "9999-12-31")
	if err != nil {
		return nil, err
	}
	var receipts []string
	for _, s := range sources {
		if s.TransactionID == nil || matches[*s.TransactionID] == 0 || s.PlaidItemID != itemID || s.Product != "investment" || s.Outcome != "booked" || s.CashTransactionID != nil {
			continue
		}
		row := byID[*s.TransactionID]
		if row == nil || row.PlaidTransactionID == nil || s.ProviderID != *row.PlaidTransactionID || s.ProviderAccountID != *a.PlaidAccountID {
			continue
		}
		// Compare both directions to the same original quote-currency flow.
		original := *row
		original.AssetID = p.usd
		changes, _, err := previewPlaidSource(ctx, tx, s, a, original, model.Transaction{})
		if err != nil {
			return nil, err
		}
		if len(changes) != 1 || changes[0].after == nil {
			continue
		}
		next := changes[0].after
		if next.Kind != model.KindFlow || next.AssetID == p.usd || !next.Amount.Equal(row.Amount) || !next.TransactionDate.Equal(row.TransactionDate) {
			continue
		}
		var input struct {
			ID                     string `json:"investment_transaction_id"`
			Account                string `json:"account_id"`
			Security               string `json:"security_id"`
			Type, Subtype          string
			Amount, Quantity, Fees *decimal.Decimal
		}
		var security struct {
			ID string `json:"security_id"`
		}
		if json.Unmarshal([]byte(s.Payload), &input) != nil || json.Unmarshal([]byte(s.Security), &security) != nil ||
			input.ID != s.ProviderID || input.Account != s.ProviderAccountID || input.Security == "" || input.Security != security.ID ||
			input.Type != "transfer" || input.Subtype != "transfer" || input.Amount == nil || input.Quantity == nil || input.Fees == nil ||
			!input.Fees.IsZero() || !input.Amount.Neg().Equal(row.Amount) || !input.Quantity.Equal(row.Amount) {
			return nil, ErrReplayChanged
		}
		if p.unit == 0 {
			asset, err := repository.NewAssetRepository(tx).GetByID(ctx, next.AssetID)
			if err != nil {
				return nil, err
			}
			if asset.Symbol != "USDC" || asset.Kind != model.AssetKindCrypto {
				continue
			}
			p.unit = asset.ID
		}
		if next.AssetID != p.unit {
			continue
		}
		if undo {
			if row.AssetID != p.unit || row.CategoryID == nil || *row.CategoryID != p.category {
				return nil, ErrReplayChanged
			}
			row.AssetID, row.CategoryID = p.usd, nil
		}
		if row.AssetID != p.usd || !untouched(*row, 0) {
			return nil, ErrReplayChanged
		}
		p.Transfers = append(p.Transfers, row.ID)
		receipts = append(receipts, fmt.Sprintf("%d:%d:%s", matches[row.ID], s.ID, s.PayloadDigest))
		p.delta = p.delta.Sub(row.Amount)
	}
	if len(p.Transfers) != 12 {
		return nil, ErrReplayChanged
	}
	return receipts, nil
}

func untouched(t model.Transaction, systemCategory int64) bool {
	return (t.CategoryID == nil || (systemCategory != 0 && *t.CategoryID == systemCategory)) && t.TransferPairID == nil && !t.Pending && !t.IsTransfer && t.Notes == nil && len(t.Tags) == 0 &&
		t.HiddenAt == nil && t.MerchantEditedAt == nil && t.AcknowledgedAt == nil && t.AcknowledgedNote == nil && t.ReviewedAt == nil &&
		t.CategorizationMethod == nil && t.CategorizationRuleID == nil && t.ImportJobID == nil && t.RestoredAfterUserDeleteAt == nil
}

// The first confirmed unit observation already includes the transfers. Use
// the ordinary historical rebase and refuse any plan except one opening.
func (p *replayPlan) offsets(ledger []model.Transaction, obs []model.AccountBalanceObservation, undo bool, recon int64) error {
	var unitObs []model.AccountBalanceObservation
	for _, o := range obs {
		if o.AssetID == p.usd {
			return ErrReplayChanged
		}
		if o.AssetID == p.unit {
			unitObs = append(unitObs, o)
		}
	}
	var anchors []model.Transaction
	var movements []balanceMovement
	linked := map[int64][]model.Transaction{}
	last := map[int64]int64{}
	previous := map[int64]int64{}
	for i := range ledger {
		t := &ledger[i]
		if (!t.DeletedAt.Valid && t.DeletedBy != nil) || t.DeletedAt.Valid && (!undo || t.Kind != model.KindAdjustment || t.Source != "system") {
			return ErrReplayChanged
		}
		if t.CausedByObservationID != nil {
			id := *t.CausedByObservationID
			linked[id] = append(linked[id], *t)
		}
		previous[t.ID] = last[t.AssetID]
		last[t.AssetID] = t.ID
		if slices.Contains(p.Transfers, t.ID) {
			movements = append(movements, balanceMovement{t.TransactionDate, t.Amount})
		}
		if t.AssetID == p.usd && t.Kind == model.KindOpeningBalance {
			return ErrReplayChanged
		}
		if t.AssetID != p.unit {
			continue
		}
		if t.Kind == model.KindOpeningBalance {
			if p.Opening != 0 || !untouched(*t, recon) || t.Source != "system" || t.CausedByObservationID == nil {
				return ErrReplayChanged
			}
			p.Opening = t.ID
			if undo {
				t.Amount = t.Amount.Sub(p.delta)
			}
			p.opening = t.Amount
		}
		if t.Kind == model.KindOpeningBalance || t.Kind == model.KindAdjustment {
			anchors = append(anchors, *t)
		}
	}
	plans := planPlaidRebase(p.user, observedPositionKey{p.account, p.unit}, movements, true, unitObs, anchors)
	if len(plans) != 1 || plans[0].before == nil || plans[0].before.ID != p.Opening || plans[0].after == nil ||
		!plans[0].after.Amount.Equal(p.opening.Add(p.delta)) || !p.opening.IsNegative() || !plans[0].after.Amount.IsPositive() {
		return ErrReplayChanged
	}
	// A cancelling amount alone is insufficient: both rows must exactly
	// follow the two components of one snapshot and return to the prior value.
	byAsset := map[int64][]model.AccountBalanceObservation{}
	for _, o := range obs {
		byAsset[o.AssetID] = append(byAsset[o.AssetID], o)
	}
	for _, series := range byAsset {
		slices.Reverse(series)
		for i := 1; i+1 < len(series); i++ {
			prior, a, b := series[i-1], series[i], series[i+1]
			if !b.AsOf.Equal(a.AsOf) || prior.AsOf.Equal(a.AsOf) || (i+2 < len(series) && series[i+2].AsOf.Equal(b.AsOf)) ||
				!b.ObservedQuantity.Equal(prior.ObservedQuantity) || prior.Source != "plaid" || prior.ImportJobID != nil {
				continue
			}
			first, second := linked[a.ID], linked[b.ID]
			if len(first) != 1 || len(second) != 1 {
				continue
			}
			x, y := first[0], second[0]
			valid := func(t model.Transaction, o model.AccountBalanceObservation) bool {
				return t.Source == "system" && t.Kind == model.KindAdjustment && t.AssetID == o.AssetID &&
					t.DeletedAt.Valid == undo && untouched(t, recon) && o.Source == "plaid" && o.ImportJobID == nil &&
					t.TransactionDate.Equal(o.AsOf.UTC().Truncate(24*time.Hour))
			}
			if valid(x, a) && valid(y, b) && previous[y.ID] == x.ID && !x.Amount.IsZero() && x.Amount.Equal(y.Amount.Neg()) &&
				x.Amount.Equal(a.ObservedQuantity.Sub(prior.ObservedQuantity)) {
				p.Adjustments = append(p.Adjustments, x.ID, y.ID)
			}
		}
	}
	slices.Sort(p.Adjustments)
	if len(p.Adjustments) != 136 {
		return ErrReplayChanged
	}
	return nil
}

func (p *replayPlan) write(tx *gorm.DB, undo bool) error {
	// Keep original row versions as part of the recovery digest. Any later
	// ordinary edit (including a change followed by a revert) invalidates it.
	flows := map[string]any{"asset_id": p.unit, "category_id": p.category}
	removed := map[string]any{"deleted_at": p.Batch, "deleted_by": model.DeletedBySync}
	opening, cash := p.opening.Add(p.delta), p.cash.Add(p.delta)
	if undo {
		flows = map[string]any{"asset_id": p.usd, "category_id": nil}
		removed = map[string]any{"deleted_at": nil, "deleted_by": nil}
		opening, cash = p.opening, p.cash
	}
	update := func(rows []int64, fields map[string]any) error {
		r := tx.Unscoped().Model(&model.Transaction{}).Where("user_id=? AND account_id=? AND id IN ?", p.user, p.account, rows).UpdateColumns(fields)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != int64(len(rows)) {
			return ErrReplayChanged
		}
		return nil
	}
	if err := update(p.Transfers, flows); err != nil {
		return err
	}
	if err := update([]int64{p.Opening}, map[string]any{"amount": opening}); err != nil {
		return err
	}
	if err := update(p.Adjustments, removed); err != nil {
		return err
	}
	// Opening and unit debits cancel. Only the unconfirmed quote fold moves.
	r := tx.Model(&model.Position{}).Where("user_id=? AND account_id=? AND asset_id=?", p.user, p.account, p.usd).UpdateColumn("quantity", cash)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return ErrReplayChanged
	}
	return nil
}
