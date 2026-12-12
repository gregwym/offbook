package plaid

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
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
	Batch       time.Time       `json:"batch"`
	Revision    string          `json:"revision"`
	Transfers   []int64         `json:"transfers"`
	Adjustments []int64         `json:"adjustments"`
	Openings    []int64         `json:"openings"`
	CashChange  decimal.Decimal `json:"cash_change"`
}

type replayPlan struct {
	ReplayReport
	user, account, usd int64
	openingVersion     string
	cash               decimal.Decimal
	pins               []string
	edits              map[int64]map[string]any
	legs               map[int64][]model.Transaction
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
		if undo {
			// Restore checks the original receipt against the reconstructed
			// before-image. An apply never takes its version from the caller.
			p.openingVersion, _, _ = strings.Cut(in.Revision, ":")
		}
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
		check := replayPlan{user: user, account: account, openingVersion: p.openingVersion}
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
	p.edits = make(map[int64]map[string]any)
	units, receipts, err := p.transfers(tx, a, itemID, ledger, undo)
	if err != nil {
		return err
	}
	recon, err := repository.NewCategoryRepository(tx).ReconciliationID(ctx)
	if err != nil {
		return err
	}
	if err := p.openings(ledger, observations, units, undo, recon); err != nil {
		return err
	}
	// A fresh preview proves the data is current, not that these rows were
	// approved. Pin the owner, local and provider accounts, and exact write set.
	slices.Sort(p.Transfers)
	slices.Sort(p.pins)
	scope, err := json.Marshal([]any{p.user, p.account, *a.PlaidAccountID, p.pins})
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(scope)) != approved {
		return ErrReplayChanged
	}
	var linked int64
	ids := append(slices.Clone(p.Transfers), p.Adjustments...)
	ids = append(ids, p.Openings...)
	if err := tx.Raw(`SELECT (SELECT count(*) FROM transaction_splits WHERE user_id=? AND transaction_id IN ?)
 + (SELECT count(*) FROM transactions WHERE user_id=? AND transfer_pair_id IN ?)`, p.user, ids, p.user, ids).Scan(&linked).Error; err != nil {
		return err
	}
	if linked != 0 {
		return ErrReplayChanged
	}
	balances := map[int64]decimal.Decimal{}
	for _, row := range ledger {
		if !row.Pending {
			balances[row.AssetID] = balances[row.AssetID].Add(row.Amount)
		}
	}
	var found int
	for i, pos := range positions {
		if _, target := units[pos.AssetID]; pos.AssetID != p.usd && !target {
			continue
		}
		found++
		if undo && pos.AssetID == p.usd {
			pos.Quantity = pos.Quantity.Sub(p.CashChange)
		}
		if !pos.Quantity.Equal(balances[pos.AssetID]) {
			return ErrReplayChanged
		}
		positions[i] = pos
	}
	if found != len(units)+1 {
		return ErrReplayChanged
	}
	p.cash = balances[p.usd]
	// The only reversible fields have fixed original values or an exact
	// inverse. Include every other ledger field and original row version.
	// Every successful apply and restore updates this opening. PostgreSQL
	// gives its new row version a different xmin even when all business
	// fields are restored. A rolled-back write leaves the preview valid.
	if p.openingVersion == "" {
		if err := tx.Raw("SELECT xmin::text FROM transactions WHERE user_id=? AND account_id=? AND id=?", p.user, p.account, p.Openings[0]).Row().Scan(&p.openingVersion); err != nil {
			return err
		}
	}
	raw, err := json.Marshal([]any{p.openingVersion, p.Batch, p.user, p.account, itemID, ledger, positions, observations, receipts, p.Transfers, p.Adjustments, p.Openings})
	if err != nil {
		return err
	}
	p.Revision = fmt.Sprintf("%s:%x", p.openingVersion, sha256.Sum256(raw))
	return nil
}

func untouched(t model.Transaction, systemCategory int64) bool {
	return (t.CategoryID == nil || (systemCategory != 0 && *t.CategoryID == systemCategory)) && t.TransferPairID == nil && !t.Pending && !t.IsTransfer && t.Notes == nil && len(t.Tags) == 0 &&
		t.HiddenAt == nil && t.MerchantEditedAt == nil && t.AcknowledgedAt == nil && t.AcknowledgedNote == nil && t.ReviewedAt == nil &&
		t.CategorizationMethod == nil && t.CategorizationRuleID == nil && t.ImportJobID == nil && t.RestoredAfterUserDeleteAt == nil
}

// Replay only the single-security transfers. Derive both directions from the
// archived quote amount and the same mapping used for a normal preview.
func (p *replayPlan) transfers(tx *gorm.DB, a *model.Account, itemID int64, ledger []model.Transaction, undo bool) (map[int64]decimal.Decimal, []string, error) {
	ctx := tx.Statement.Context
	sources, err := plaidsource.New(tx).Replay(ctx, p.user, p.account, "0001-01-01", "9999-12-31")
	if err != nil {
		return nil, nil, err
	}
	byID := map[int64]*model.Transaction{}
	counts := map[string]int{}
	for i := range ledger {
		t := &ledger[i]
		byID[t.ID] = t
		if t.PlaidTransactionID != nil {
			counts[*t.PlaidTransactionID]++
		}
	}
	units := map[int64]decimal.Decimal{}
	p.legs = map[int64][]model.Transaction{}
	var receipts []string
	for _, s := range sources {
		if s.Product != "investment" || s.Outcome != "booked" || s.TransactionID == nil || s.CashTransactionID != nil || s.PlaidItemID != itemID || s.ProviderAccountID != *a.PlaidAccountID {
			continue
		}
		t := byID[*s.TransactionID]
		if t == nil || t.Source != "plaid" || t.Kind != model.KindFlow || t.PlaidTransactionID == nil || *t.PlaidTransactionID != s.ProviderID {
			continue
		}
		var in struct {
			ID               string `json:"investment_transaction_id"`
			Account          string `json:"account_id"`
			Security         string `json:"security_id"`
			Cancel           string `json:"cancel_transaction_id"`
			Type, Subtype    string
			Amount, Quantity *decimal.Decimal
		}
		var sec struct {
			ID     string `json:"security_id"`
			Symbol string `json:"ticker_symbol"`
			Type   string
		}
		if json.Unmarshal([]byte(s.Payload), &in) != nil || json.Unmarshal([]byte(s.Security), &sec) != nil ||
			in.Type != "transfer" || in.Subtype != "transfer" || sec.Type != "cryptocurrency" ||
			(sec.Symbol != "BTC" && sec.Symbol != "ETH" && sec.Symbol != "SOL") {
			continue
		}
		if s.BookedDate != t.TransactionDate.Format(time.DateOnly) || in.ID != s.ProviderID || in.Account != s.ProviderAccountID || in.Security == "" || in.Security != sec.ID || in.Cancel != "" || in.Amount == nil || in.Quantity == nil ||
			counts[s.ProviderID] != 1 || !untouched(*t, 0) || t.CausedByObservationID != nil || t.DeletedAt.Valid || t.DeletedBy != nil {
			return nil, nil, ErrReplayChanged
		}
		original := *t
		original.AssetID, original.Amount = p.usd, in.Amount.Neg()
		changes, _, err := previewPlaidSource(ctx, tx, s, a, original, model.Transaction{})
		if err != nil {
			return nil, nil, err
		}
		if len(changes) != 1 || changes[0].after == nil {
			return nil, nil, ErrReplayChanged
		}
		next := changes[0].after
		if next.AssetID == p.usd || !next.Amount.Equal(*in.Quantity) || next.Kind != t.Kind || next.Pending ||
			!next.TransactionDate.Equal(t.TransactionDate) || !samePostedDate(next.PostedDate, t.PostedDate) ||
			sourceText(next.Description) != sourceText(t.Description) || sourceText(next.MerchantName) != sourceText(t.MerchantName) {
			return nil, nil, ErrReplayChanged
		}
		want, to := &original, next
		if undo {
			want, to = next, &original
		}
		if t.AssetID != want.AssetID || !t.Amount.Equal(want.Amount) {
			return nil, nil, ErrReplayChanged
		}
		p.edits[t.ID] = map[string]any{"asset_id": to.AssetID, "amount": to.Amount}
		p.legs[next.AssetID] = append(p.legs[next.AssetID], *next)
		*t = original
		p.Transfers = append(p.Transfers, t.ID)
		units[next.AssetID] = units[next.AssetID].Add(next.Amount)
		p.CashChange = p.CashChange.Sub(original.Amount)
		p.pins = append(p.pins, fmt.Sprintf("%d/%d/%s/%s/%s/%s", t.ID, s.ID, t.TransactionDate.Format(time.DateOnly), sec.Symbol, original.Amount, next.Amount))
		receipts = append(receipts, s.PayloadDigest)
	}
	if len(units) != 3 {
		return nil, nil, ErrReplayChanged
	}
	slices.Sort(receipts)
	return units, receipts, nil
}

// Each selected transfer predates the first pair. Folding the pair into
// the opening and subtracting the transfers once preserves every later fold.
func (p *replayPlan) openings(ledger []model.Transaction, observations []model.AccountBalanceObservation, units map[int64]decimal.Decimal, undo bool, recon int64) error {
	series := map[int64][]model.AccountBalanceObservation{}
	for _, o := range observations {
		if o.AssetID == p.usd {
			return ErrReplayChanged
		}
		series[o.AssetID] = append(series[o.AssetID], o)
	}
	var assets []int64
	for id := range units {
		assets = append(assets, id)
	}
	slices.Sort(assets)
	for _, id := range assets {
		obs := series[id]
		n := len(obs)
		if n < 2 {
			return ErrReplayChanged
		}
		a, b := obs[n-1], obs[n-2]
		if a.Source != "plaid" || b.Source != "plaid" || a.ImportJobID != nil || b.ImportJobID != nil || !a.AsOf.Equal(b.AsOf) || (n > 2 && obs[n-3].AsOf.Equal(a.AsOf)) {
			return ErrReplayChanged
		}
		first := a.AsOf.UTC().Truncate(24 * time.Hour)
		oldDate, newDate := first, first
		var open, adj *model.Transaction
		days := map[time.Time]decimal.Decimal{}
		for i := range ledger {
			t := &ledger[i]
			if t.AssetID == p.usd && t.Kind == model.KindOpeningBalance {
				return ErrReplayChanged
			}
			if t.AssetID != id || t.Pending {
				continue
			}
			if t.Kind == model.KindOpeningBalance {
				if open != nil {
					return ErrReplayChanged
				}
				open = t
				continue
			}
			if t.CausedByObservationID != nil && *t.CausedByObservationID == b.ID {
				if adj != nil {
					return ErrReplayChanged
				}
				adj = t
				continue
			}
			if t.Source == "plaid" && t.TransactionDate.Before(oldDate) {
				oldDate = t.TransactionDate
			}
			days[t.TransactionDate] = days[t.TransactionDate].Add(t.Amount)
		}
		for _, leg := range p.legs[id] {
			if !leg.TransactionDate.Before(first) {
				return ErrReplayChanged
			}
			if leg.TransactionDate.Before(newDate) {
				newDate = leg.TransactionDate
			}
			days[leg.TransactionDate] = days[leg.TransactionDate].Add(leg.Amount)
		}
		if oldDate.Before(newDate) {
			newDate = oldDate
		}
		if open == nil || adj == nil || open.Source != "system" || adj.Source != "system" || adj.Kind != model.KindAdjustment ||
			!untouched(*open, recon) || !untouched(*adj, recon) || open.CausedByObservationID == nil || open.DeletedAt.Valid || open.DeletedBy != nil ||
			adj.DeletedAt.Valid != undo || (!undo && adj.DeletedBy != nil) || !adj.TransactionDate.Equal(first) ||
			!adj.Amount.Equal(b.ObservedQuantity.Sub(a.ObservedQuantity)) || adj.Amount.IsZero() {
			return ErrReplayChanged
		}
		shift := adj.Amount.Sub(units[id])
		if undo {
			if *open.CausedByObservationID != b.ID || !open.TransactionDate.Equal(newDate) {
				return ErrReplayChanged
			}
			open.Amount, open.TransactionDate, open.CausedByObservationID = open.Amount.Sub(shift), oldDate, &a.ID
			adj.DeletedAt = gorm.DeletedAt{}
			adj.DeletedBy = nil
		}
		if *open.CausedByObservationID != a.ID || !open.TransactionDate.Equal(oldDate) || !open.Amount.IsNegative() {
			return ErrReplayChanged
		}
		amount := open.Amount.Add(shift)
		if amount.IsNegative() {
			return ErrReplayChanged
		}
		days[newDate] = days[newDate].Add(amount)
		dates := make([]time.Time, 0, len(days))
		for day := range days {
			dates = append(dates, day)
		}
		slices.SortFunc(dates, time.Time.Compare)
		balance := decimal.Zero
		for _, day := range dates {
			balance = balance.Add(days[day])
			if balance.IsNegative() {
				return ErrReplayChanged
			}
		}
		p.pins = append(p.pins, fmt.Sprintf("O/%d/%d/%d/%d/%s/%s/%s", open.ID, adj.ID, a.ID, b.ID, oldDate.Format(time.DateOnly), open.Amount, adj.Amount))
		p.Openings = append(p.Openings, open.ID)
		p.Adjustments = append(p.Adjustments, adj.ID)
		if undo {
			p.edits[open.ID] = map[string]any{"amount": open.Amount, "transaction_date": oldDate, "caused_by_observation_id": a.ID}
			p.edits[adj.ID] = map[string]any{"deleted_at": nil, "deleted_by": nil}
		} else {
			p.edits[open.ID] = map[string]any{"amount": amount, "transaction_date": newDate, "caused_by_observation_id": b.ID}
			p.edits[adj.ID] = map[string]any{"deleted_at": p.Batch, "deleted_by": model.DeletedBySync}
		}
	}
	return nil
}

func (p *replayPlan) write(tx *gorm.DB, undo bool) error {
	for _, id := range append(append(slices.Clone(p.Transfers), p.Adjustments...), p.Openings...) {
		fields := p.edits[id]
		r := tx.Unscoped().Model(&model.Transaction{}).Where("user_id=? AND account_id=? AND id=?", p.user, p.account, id).UpdateColumns(fields)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return ErrReplayChanged
		}
	}
	cash := p.cash
	if !undo {
		cash = cash.Add(p.CashChange)
	}
	r := tx.Model(&model.Position{}).Where("user_id=? AND account_id=? AND asset_id=?", p.user, p.account, p.usd).UpdateColumn("quantity", cash)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return ErrReplayChanged
	}
	return nil
}
