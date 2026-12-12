package plaid

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
)

type SourcePreview struct {
	Sources  int                  `json:"sources"`
	Changes  []SourcePreviewEntry `json:"changes"`
	Excluded []SourcePreviewSkip  `json:"excluded"`
	Balances []SourceBalancePoint `json:"balances"`
}

type SourcePreviewEntry struct {
	SourceID int64              `json:"source_id,omitempty"`
	Before   *SourcePreviewLine `json:"before,omitempty"`
	After    *SourcePreviewLine `json:"after,omitempty"`
}

type SourcePreviewLine struct {
	ID          int64           `json:"id,omitempty"`
	Symbol      string          `json:"symbol"`
	Date        string          `json:"date"`
	Kind        string          `json:"kind"`
	Amount      decimal.Decimal `json:"amount"`
	Description string          `json:"description,omitempty"`
	Merchant    string          `json:"merchant,omitempty"`
	PostedDate  string          `json:"posted_date,omitempty"`
	Pending     bool            `json:"pending"`
}

type SourcePreviewSkip struct {
	SourceID int64  `json:"source_id"`
	Reason   string `json:"reason"`
}

type SourceBalancePoint struct {
	Symbol     string           `json:"symbol"`
	AssetID    int64            `json:"asset_id"`
	Date       string           `json:"date"`
	Before     *decimal.Decimal `json:"before,omitempty"`
	After      *decimal.Decimal `json:"after,omitempty"`
	Difference decimal.Decimal  `json:"difference"`
}

func (s *SourceService) Preview(ctx context.Context, userID, accountID int64, from, to string) (SourcePreview, error) {
	out := SourcePreview{Changes: []SourcePreviewEntry{}, Excluded: []SourcePreviewSkip{}, Balances: []SourceBalancePoint{}}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		account, err := repository.NewAccountRepository(tx).GetByID(ctx, userID, accountID)
		if err != nil {
			return err
		}
		rows, err := plaidsource.New(tx).Replay(ctx, userID, accountID, from, to)
		if err != nil || len(rows) == 0 {
			return err
		}
		out.Sources = len(rows)
		var ledger []model.Transaction
		if err := tx.Unscoped().Where("user_id = ? AND account_id = ?", userID, accountID).
			Order("transaction_date, id").Find(&ledger).Error; err != nil {
			return err
		}
		assetRepo := repository.NewAssetRepository(tx)
		quote, err := assetRepo.GetByID(ctx, account.PrimaryQuoteAssetID)
		if err != nil {
			return err
		}
		account.Currency = quote.Symbol
		changes, excluded, err := collectSourceChanges(ctx, tx, account, rows, ledger)
		if err != nil {
			return err
		}
		out.Excluded = excluded
		if len(changes) == 0 {
			return nil
		}
		observations, err := repository.NewBalanceObservationRepository(tx).ListByAccount(ctx, userID, accountID)
		if err != nil {
			return err
		}
		changes, balancePoints := projectSourceBalances(account, ledger, observations, changes, to)
		symbols := map[int64]string{quote.ID: quote.Symbol}
		for _, change := range changes {
			if change.before != nil {
				symbols[change.before.AssetID] = ""
			}
			if change.after != nil {
				symbols[change.after.AssetID] = ""
			}
		}
		symbols[quote.ID] = quote.Symbol
		for assetID, symbol := range symbols {
			if symbol != "" {
				continue
			}
			asset, err := assetRepo.GetByID(ctx, assetID)
			if err != nil {
				return err
			}
			symbols[assetID] = asset.Symbol
		}
		line := func(row *model.Transaction) *SourcePreviewLine {
			if row == nil {
				return nil
			}
			return &SourcePreviewLine{ID: row.ID, Symbol: symbols[row.AssetID], Date: row.TransactionDate.Format(time.DateOnly),
				Kind: row.Kind, Amount: row.Amount, Pending: row.Pending, Description: sourceText(row.Description),
				Merchant: sourceText(row.MerchantName), PostedDate: optionalPreviewDate(row.PostedDate)}
		}
		for _, change := range changes {
			out.Changes = append(out.Changes, SourcePreviewEntry{SourceID: change.sourceID, Before: line(change.before), After: line(change.after)})
		}
		for i := range balancePoints {
			balancePoints[i].Symbol = symbols[balancePoints[i].AssetID]
		}
		out.Balances = balancePoints
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	return out, err
}

type sourceLedgerChange struct {
	ledgerPreviewChange
	sourceID int64
}

func collectSourceChanges(ctx context.Context, tx *gorm.DB, account *model.Account, rows []plaidsource.ReplayRow,
	ledger []model.Transaction,
) ([]sourceLedgerChange, []SourcePreviewSkip, error) {
	byID := make(map[int64]model.Transaction, len(ledger))
	byProviderID := make(map[string]model.Transaction)
	for _, row := range ledger {
		byID[row.ID] = row
		if row.PlaidTransactionID != nil {
			byProviderID[*row.PlaidTransactionID] = row
		}
	}
	resolve := func(id *int64, providerID string) model.Transaction {
		if id != nil {
			if row, ok := byID[*id]; ok {
				return row
			}
		}
		return byProviderID[providerID]
	}
	seen := make(map[int64]bool)
	var changes []sourceLedgerChange
	skipped := []SourcePreviewSkip{}
	for _, row := range rows {
		ledger := resolve(row.TransactionID, row.ProviderID)
		var cash model.Transaction
		if row.Product == "investment" {
			cash = resolve(row.CashTransactionID, row.ProviderID+":cash")
		}
		if seen[ledger.ID] || seen[cash.ID] {
			continue
		}
		proposed, reason, err := previewPlaidSource(ctx, tx, row, account, ledger, cash)
		if err != nil {
			return nil, nil, err
		}
		if reason != "" {
			skipped = append(skipped, SourcePreviewSkip{SourceID: row.ID, Reason: reason})
			continue
		}
		for _, id := range []int64{ledger.ID, cash.ID} {
			if id != 0 {
				seen[id] = true
			}
		}
		for _, change := range proposed {
			changes = append(changes, sourceLedgerChange{ledgerPreviewChange: change, sourceID: row.ID})
		}
	}
	return changes, skipped, nil
}

func projectSourceBalances(account *model.Account, ledger []model.Transaction, allObs []model.AccountBalanceObservation,
	changes []sourceLedgerChange, to string,
) ([]sourceLedgerChange, []SourceBalancePoint) {
	before := map[int64][]model.Transaction{}
	observation := map[int64][]model.AccountBalanceObservation{}
	movements := map[int64][]balanceMovement{}
	investment := model.IsPortfolioAccountType(account.AccountType)
	for _, row := range ledger {
		if !row.DeletedAt.Valid {
			before[row.AssetID] = append(before[row.AssetID], row)
		}
	}
	for _, row := range allObs {
		observation[row.AssetID] = append(observation[row.AssetID], row)
	}
	for _, change := range changes {
		if sameBalanceMovement(change.before, change.after) {
			continue
		}
		if change.before != nil {
			row := change.before
			movements[row.AssetID] = append(movements[row.AssetID], balanceMovement{row.TransactionDate, row.Amount.Neg()})
		}
		if change.after != nil {
			row := change.after
			movements[row.AssetID] = append(movements[row.AssetID], balanceMovement{row.TransactionDate, row.Amount})
		}
	}
	balances := []SourceBalancePoint{}
	assetIDs := make([]int64, 0, len(movements))
	for assetID := range movements {
		assetIDs = append(assetIDs, assetID)
	}
	slices.Sort(assetIDs)
	for _, assetID := range assetIDs {
		existing := before[assetID]
		observed := observation[assetID]
		var anchors []model.Transaction
		for _, row := range existing {
			if row.Kind == model.KindOpeningBalance || row.Kind == model.KindAdjustment {
				anchors = append(anchors, row)
			}
		}
		key := observedPositionKey{account.ID, assetID}
		rebaseMovements := movements[assetID]
		if !investment {
			rebaseMovements = historicalPreviewMovements(account, assetID, anchors, observed, rebaseMovements)
		}
		for _, plan := range planPlaidRebase(account.UserID, key, rebaseMovements, investment, observed, anchors) {
			changes = append(changes, sourceLedgerChange{ledgerPreviewChange: plan})
		}
		if account.IsActive && account.PlaidItemID != nil {
			changes = alignPreviewOpenings(assetID, existing, observed, changes)
		}
		balances = append(balances, previewBalancePoints(assetID, existing, observed, changes, to)...)
	}
	return changes, balances
}

func optionalPreviewDate(date *time.Time) string {
	if date == nil {
		return ""
	}
	return date.Format(time.DateOnly)
}

func sameBalanceMovement(before, after *model.Transaction) bool {
	return before != nil && after != nil && before.AssetID == after.AssetID && before.Amount.Equal(after.Amount) &&
		before.TransactionDate.Equal(after.TransactionDate) && before.Pending == after.Pending
}

func historicalPreviewMovements(account *model.Account, assetID int64, anchors []model.Transaction,
	obs []model.AccountBalanceObservation, movement []balanceMovement,
) []balanceMovement {
	if !account.IsActive || account.PlaidItemID == nil || account.PrimaryQuoteAssetID != assetID {
		return nil
	}
	dates := previewOpeningDates(obs)
	hasOpening := slices.ContainsFunc(anchors, func(row model.Transaction) bool {
		if row.Kind != model.KindOpeningBalance || row.Source != "system" || row.ImportJobID != nil || row.CausedByObservationID == nil {
			return false
		}
		_, ok := dates[*row.CausedByObservationID]
		return ok
	})
	if !hasOpening {
		return nil
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	return slices.DeleteFunc(slices.Clone(movement), func(m balanceMovement) bool { return !m.date.Before(today) })
}
