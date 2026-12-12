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

var ErrReplayChanged = errors.New("investment repair evidence changed")

type ReplayRequest struct {
	Action   string `json:"action" binding:"required,oneof=preview apply"`
	Revision string `json:"revision"`
}

// The private preview doubles as recovery evidence. No amounts come from the caller.
type ReplayReport struct {
	Revision    string                     `json:"revision"`
	Changes     []ReplayChange             `json:"changes"`
	Positions   []model.Position           `json:"positions"`
	CashReports []int64                    `json:"cash_reports"`
	Closing     map[string]decimal.Decimal `json:"closing"`
}
type ReplayChange struct {
	ID      int64           `json:"id"`
	Was     string          `json:"was"`
	Before  decimal.Decimal `json:"before"`
	OldDate string          `json:"old_date"`
	Symbol  string          `json:"symbol"`
	Amount  decimal.Decimal `json:"amount"`
	Date    string          `json:"date"`
	Remove  bool            `json:"remove"`
}

type repair struct {
	ReplayReport
	ids           map[string]int64
	user, account int64
}

func digest(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

func (s *SourceService) ReplayOnce(ctx context.Context, user, account int64, in ReplayRequest) (ReplayReport, error) {
	ctx = logging.WithPrivateLogs(ctx)
	preview := in.Action == "preview"
	// An apply may wait for a sync. Its first evidence query must see the
	// commit that released the lock, not the snapshot from the lock request.
	isolation := sql.LevelReadCommitted
	if preview {
		isolation = sql.LevelRepeatableRead
	}
	p := repair{user: user, account: account, ids: map[string]int64{}}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if !preview {
			if in.Action != "apply" || in.Revision == "" {
				return ErrReplayChanged
			}
			if err := lockPlaidLedger(ctx, tx, user); err != nil {
				return err
			}
		}
		if err := p.load(tx, s.replayScope, !preview); err != nil {
			return err
		}
		if preview {
			return nil
		}
		if p.Revision != in.Revision {
			return ErrReplayChanged
		}
		return p.write(tx)
	}, &sql.TxOptions{Isolation: isolation, ReadOnly: preview})
	if err != nil {
		return ReplayReport{}, err
	}
	return p.ReplayReport, nil
}

func (p *repair) load(tx *gorm.DB, approved string, lock bool) error {
	ctx := tx.Statement.Context
	scoped := func() *gorm.DB {
		q := tx.Where("user_id=? AND account_id=?", p.user, p.account).Order("id")
		if lock {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		return q
	}
	q := tx
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	a, err := repository.NewAccountRepository(q).GetByID(ctx, p.user, p.account)
	if err != nil {
		return err
	}
	if !a.IsActive || a.AccountType != "investment" || a.PlaidItemID == nil || a.PlaidAccountID == nil {
		return ErrReplayChanged
	}
	var item int64
	if err := tx.Model(&model.PlaidItem{}).Where("user_id=? AND plaid_item_id=? AND status='active' AND investment_transactions_enabled AND lower(institution_name)='coinbase'", p.user, *a.PlaidItemID).Pluck("id", &item).Error; err != nil {
		return err
	}
	if item == 0 {
		return ErrReplayChanged
	}
	var ledger []model.Transaction
	var obs []model.AccountBalanceObservation
	if err := scoped().Find(&ledger).Error; err != nil {
		return err
	}
	if err := scoped().Find(&p.Positions).Error; err != nil {
		return err
	}
	if err := scoped().Find(&obs).Error; err != nil {
		return err
	}
	var sourceIDs []int64
	if err := scoped().Model(&plaidsource.Row{}).Pluck("id", &sourceIDs).Error; err != nil {
		return err
	}
	sources, err := plaidsource.New(tx).Replay(ctx, p.user, p.account, "0001-01-01", "9999-12-31")
	if err != nil {
		return err
	}
	if len(sourceIDs) != len(sources) {
		return ErrReplayChanged
	}
	slices.SortFunc(sources, func(a, b plaidsource.ReplayRow) int { return int(a.ID - b.ID) })
	symbols := map[int64]string{}
	for _, pos := range p.Positions {
		asset, err := repository.NewAssetRepository(tx).GetByID(ctx, pos.AssetID)
		if err != nil {
			return err
		}
		if p.ids[asset.Symbol] != 0 || asset.Symbol == "ETH2" {
			return ErrReplayChanged
		}
		p.ids[asset.Symbol] = asset.ID
		symbols[asset.ID] = asset.Symbol
	}
	if p.ids["USD"] != a.PrimaryQuoteAssetID {
		return ErrReplayChanged
	}
	reconciliationID, err := repository.NewCategoryRepository(tx).ReconciliationID(ctx)
	if err != nil {
		return err
	}
	pins := []any{p.user, p.account, *a.PlaidAccountID}
	linked := map[int64]int64{}
	byID := map[int64]model.Transaction{}
	for _, t := range ledger {
		if t.Pending || t.IsTransfer || t.Notes != nil || len(t.Tags) != 0 ||
			t.HiddenAt != nil || t.ReviewedAt != nil || t.MerchantEditedAt != nil ||
			t.AcknowledgedAt != nil || t.AcknowledgedNote != nil || t.ImportJobID != nil ||
			t.RestoredAfterUserDeleteAt != nil || t.DeletedBy != nil || t.CategorizationMethod != nil ||
			t.CategorizationRuleID != nil || t.MerchantName != nil || t.PostedDate != nil || symbols[t.AssetID] == "" {
			return ErrReplayChanged
		}
		if t.CausedByObservationID != nil {
			linked[*t.CausedByObservationID] = t.AssetID
		}
		// The approved ledger came from Transactions. Its legacy system rows
		// displayed the reconciliation default but had no stored category.
		// Keep the raw ledger in the revision and reject any assigned category.
		category := t.CategoryID
		if t.Source == "system" {
			if !t.NeedsReconciliationCategory() {
				return ErrReplayChanged
			}
			category = &reconciliationID
		}
		pins = append(pins, []any{t.ID, t.AssetID, category, t.Kind, t.Amount, t.TransactionDate.Format(time.DateOnly), t.Source, t.ExternalID, t.PlaidTransactionID, t.TransferPairID, t.CausedByObservationID, t.Description, t.DescriptionClean})
		byID[t.ID] = t
	}
	for _, pos := range p.Positions {
		symbol := symbols[pos.AssetID]
		pins = append(pins, []any{pos.ID, pos.AssetID, pos.Quantity, symbol})
		if symbol == "BTC" {
			// The approved close is the ledger quantity. Bind both conflicting
			// readings as evidence, without adding them or selecting by order.
			var at time.Time
			var readings []string
			for _, o := range obs {
				if o.AssetID != pos.AssetID || o.AsOf.Before(at) {
					continue
				}
				if o.AsOf.After(at) {
					at = o.AsOf
					readings = nil
				}
				readings = append(readings, o.ObservedQuantity.String())
			}
			slices.Sort(readings)
			pins = append(pins, readings)
		}
	}
	moves := map[int64]ReplayChange{}
	for _, s := range sources {
		var in sourceInvestmentTransaction
		var sec sourceSecurity
		if s.Product != "investment" || s.Event != "investment" || s.Outcome != "booked" || s.PlaidItemID != item || s.ProviderAccountID != *a.PlaidAccountID || s.TransactionID == nil ||
			json.Unmarshal([]byte(s.Payload), &in) != nil || json.Unmarshal([]byte(s.Security), &sec) != nil ||
			in.ID != s.ProviderID || in.AccountID != s.ProviderAccountID || in.Date != s.BookedDate || in.SecurityID == nil || *in.SecurityID != sec.ID || in.CancelTransactionID != nil {
			return ErrReplayChanged
		}
		pins = append(pins, []any{s.ID, s.TransactionID, s.CashTransactionID, in, sec})
		t := byID[*s.TransactionID]
		if t.ID == 0 || sourceText(t.PlaidTransactionID) != in.ID || t.TransactionDate.Format(time.DateOnly) != in.Date {
			return ErrReplayChanged
		}
		if t.AssetID != a.PrimaryQuoteAssetID || t.Kind != model.KindFlow || in.Type == "cash" {
			continue
		}
		c, err := movement(t, in, sec)
		if err != nil {
			return err
		}
		moves[t.ID] = c
	}
	var latestCash decimal.Decimal
	for _, pos := range p.Positions {
		if pos.AssetID == p.ids["CUR:USD"] {
			latestCash = pos.Quantity
		}
	}
	latest := map[int64]model.AccountBalanceObservation{}
	for _, o := range obs {
		if o.Source != "plaid" || o.ImportJobID != nil || symbols[o.AssetID] == "" || symbols[o.AssetID] == "USD" || symbols[o.AssetID] == "ADA" {
			return ErrReplayChanged
		}
		if asset, ok := linked[o.ID]; ok {
			if asset != o.AssetID {
				return ErrReplayChanged
			}
			pins = append(pins, []any{o.ID, o.AssetID, o.ObservedQuantity, o.AsOf.UTC()})
			delete(linked, o.ID)
		}
		if !o.AsOf.Before(latest[o.AssetID].AsOf) {
			latest[o.AssetID] = o
		}
		if o.AssetID == p.ids["CUR:USD"] {
			if !o.ObservedQuantity.Equal(latestCash) {
				return ErrReplayChanged
			}
			p.CashReports = append(p.CashReports, o.ID)
		}
	}
	hash, err := digest(pins)
	if err != nil {
		return err
	}
	if hash != approved || len(linked) != 0 {
		return ErrReplayChanged
	}
	if err := p.plan(ledger, symbols, moves, latest); err != nil {
		return err
	}
	var n int64
	var ids []int64
	for _, c := range p.Changes {
		ids = append(ids, c.ID)
	}
	if err := tx.Raw(`SELECT (SELECT count(*) FROM transaction_splits WHERE transaction_id IN ?)
 + (SELECT count(*) FROM transactions WHERE transfer_pair_id IN ?)`, ids, ids).Scan(&n).Error; err != nil {
		return err
	}
	if n != 0 {
		return ErrReplayChanged
	}
	p.Revision, err = digest([]any{hash, ledger, obs, p.ReplayReport})
	return err
}

func movement(t model.Transaction, in sourceInvestmentTransaction, sec sourceSecurity) (ReplayChange, error) {
	if sec.Type == nil || *sec.Type != "cryptocurrency" || sec.TickerSymbol == nil || in.Quantity == nil || in.Amount == nil || in.Fees == nil || sourceText(in.ISOCurrencyCode) != "USD" ||
		t.TransferPairID != nil || t.CategoryID != nil || sourceText(t.Description) != in.Name {
		return ReplayChange{}, ErrReplayChanged
	}
	sym := *sec.TickerSymbol
	units, e1 := decimal.NewFromString(string(*in.Quantity))
	amount, e2 := decimal.NewFromString(string(*in.Amount))
	fee, e3 := decimal.NewFromString(string(*in.Fees))
	transfer := in.Type == "transfer" && in.Subtype == "transfer" && slices.Contains([]string{"USDC", "ATOM", "ADA", "ETH2"}, sym)
	charge := in.Type == "fee" && in.Subtype == "miscellaneous fee" && sym == "USDC" && units.IsNegative() && units.Equal(t.Amount)
	if (!transfer && !charge) || e1 != nil || e2 != nil || e3 != nil || !fee.IsZero() || !amount.Neg().Equal(t.Amount) || units.Sign()*amount.Sign() != -1 {
		return ReplayChange{}, ErrReplayChanged
	}
	day := t.TransactionDate.Format(time.DateOnly)
	return ReplayChange{ID: t.ID, Was: "USD", Before: t.Amount, OldDate: day, Symbol: sym, Amount: units, Date: day}, nil
}

// Use the approved ledger close for BTC, never the sum of conflicting reports.
// Cash uses its legacy report once. No starting balance can be inferred for ETH2.
func (p *repair) plan(ledger []model.Transaction, symbols map[int64]string, moves map[int64]ReplayChange, latest map[int64]model.AccountBalanceObservation) error {
	before := map[int64]decimal.Decimal{}
	net := map[string]decimal.Decimal{}
	first := map[string]string{}
	openings := map[string]ReplayChange{}
	for _, t := range ledger {
		before[t.AssetID] = before[t.AssetID].Add(t.Amount)
		sym := symbols[t.AssetID]
		date := t.TransactionDate.Format(time.DateOnly)
		c := ReplayChange{ID: t.ID, Was: sym, Before: t.Amount, OldDate: date, Symbol: sym, Date: date}
		switch t.Kind {
		case model.KindAdjustment:
			if t.Source != "system" || t.CausedByObservationID == nil || (sym != "BTC" && sym != "USDC") {
				return ErrReplayChanged
			}
			c.Remove = true
			p.Changes = append(p.Changes, c)
			continue
		case model.KindOpeningBalance:
			if !slices.Contains([]string{"CUR:USD", "BTC", "USDC", "ATOM"}, sym) {
				continue
			}
			if sym == "CUR:USD" {
				c.Symbol = "USD"
			}
			if t.Source != "system" || t.CausedByObservationID == nil || openings[c.Symbol].ID != 0 {
				return ErrReplayChanged
			}
			openings[c.Symbol] = c
			continue
		}
		amount := t.Amount
		if change, ok := moves[t.ID]; ok {
			p.Changes = append(p.Changes, change)
			sym, amount = change.Symbol, change.Amount
		}
		if first[sym] == "" || date < first[sym] {
			first[sym] = date
		}
		net[sym] = net[sym].Add(amount)
	}
	for _, pos := range p.Positions {
		if !before[pos.AssetID].Equal(pos.Quantity) {
			return ErrReplayChanged
		}
	}
	if !net["ADA"].IsZero() || !net["ETH2"].IsNegative() || len(p.CashReports) == 0 {
		return ErrReplayChanged
	}
	p.Closing = map[string]decimal.Decimal{"ADA": net["ADA"], "ETH2": net["ETH2"]}
	for _, sym := range []string{"USD", "BTC", "USDC", "ATOM"} {
		c := openings[sym]
		id := p.ids[c.Was]
		report := latest[id]
		if c.ID == 0 || report.ID == 0 || (sym != "BTC" && !report.ObservedQuantity.Equal(before[id])) || first[sym] == "" || first[sym] > report.AsOf.UTC().Format(time.DateOnly) {
			return ErrReplayChanged
		}
		c.Amount = before[id].Sub(net[sym])
		c.Date = first[sym]
		p.Closing[sym] = before[id]
		p.Changes = append(p.Changes, c)
	}
	return nil
}

func affected(r *gorm.DB, n int) error {
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != int64(n) {
		return ErrReplayChanged
	}
	return nil
}

func (p *repair) write(tx *gorm.DB) error {
	ctx := tx.Statement.Context
	asset, err := repository.NewAssetRepository(tx).EnsureBySymbolKind(ctx, "ETH2", model.AssetKindCrypto, "ETH2")
	if err != nil {
		return err
	}
	p.ids["ETH2"] = asset.ID
	now := time.Now().UTC()
	scoped := func(row any) *gorm.DB { return tx.Model(row).Where("user_id=? AND account_id=?", p.user, p.account) }
	for _, c := range p.Changes {
		fields := map[string]any{"asset_id": p.ids[c.Symbol], "amount": c.Amount, "transaction_date": c.Date}
		if c.Remove {
			fields = map[string]any{"deleted_at": now, "deleted_by": model.DeletedBySync}
		}
		if err := affected(scoped(&model.Transaction{}).Where("id=?", c.ID).UpdateColumns(fields), 1); err != nil {
			return err
		}
	}
	reports := scoped(&model.AccountBalanceObservation{}).Where("asset_id=? AND id IN ?", p.ids["CUR:USD"], p.CashReports)
	if err := affected(reports.UpdateColumn("asset_id", p.ids["USD"]), len(p.CashReports)); err != nil {
		return err
	}
	for _, sym := range []string{"CUR:USD", "USD", "ADA"} {
		fields := map[string]any{"quantity": p.Closing[sym]}
		if sym == "CUR:USD" {
			fields = map[string]any{"deleted_at": now}
		}
		if err := affected(scoped(&model.Position{}).Where("asset_id=?", p.ids[sym]).UpdateColumns(fields), 1); err != nil {
			return err
		}
	}
	pos := model.Position{UserID: p.user, AccountID: p.account, AssetID: asset.ID, Quantity: p.Closing["ETH2"]}
	if err := tx.Create(&pos).Error; err != nil {
		return err
	}
	// A failed fold, a stale position or a leftover legacy holding aborts every edit.
	for _, sym := range []string{"USD", "BTC", "ATOM", "USDC", "ADA", "ETH2", "CUR:USD"} {
		id := p.ids[sym]
		qty, err := repository.NewTransactionRepository(tx).FoldQuantity(ctx, p.user, p.account, id)
		if err != nil {
			return err
		}
		var n int64
		query := scoped(&model.Position{}).Where("asset_id=?", id)
		if sym != "CUR:USD" {
			query = query.Where("quantity=?", qty)
		}
		if err := query.Count(&n).Error; err != nil {
			return err
		}
		if !qty.Equal(p.Closing[sym]) || (sym != "CUR:USD" && n != 1) || (sym == "CUR:USD" && n != 0) {
			return ErrReplayChanged
		}
	}
	return nil
}
