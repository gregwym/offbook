package repository

import (
	"context"
	"time"

	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// PortfolioEntry is one ledger row of an investment account. A code that the
// owner matched to another one counts as that asset.
type PortfolioEntry struct {
	ID        int64
	AccountID int64
	AssetID   int64
	// Day is the day the row counts from (ledgerDaySQL). An opening counts from
	// the first row of its asset, whatever date it was written on, and a split
	// from the day it took effect in the market. An opening that a stock split
	// multiplied is two rows: what was held before, and a split entry with the
	// units it added.
	Day    time.Time
	Kind   string
	Amount decimal.Decimal
	// Slug and ParentSlug are those of its category, empty without one.
	Slug       string
	ParentSlug string
	PairID     *int64
	Label      string
	// HasTotalCost marks a row with an owner-filled total cost (#1261).
	HasTotalCost bool
}

// AccountAssets names holdings by account and asset, for a read that needs only
// their ledger rows.
type AccountAssets struct{ accounts, assets []int64 }

func (h *AccountAssets) Add(accountID, assetID int64) {
	h.accounts, h.assets = append(h.accounts, accountID), append(h.assets, assetID)
}

// where limits rows to these holdings. account must be a plain column, so its
// index can serve the read.
func (h AccountAssets) where(account, asset string) (string, []any) {
	return account + ` = ANY(?::bigint[]) AND (` + account + `, ` + asset + `) IN (SELECT * FROM unnest(?::bigint[], ?::bigint[]))`,
		[]any{pq.Array(h.accounts), pq.Array(h.accounts), pq.Array(h.assets)}
}

// PortfolioEntries lists every ledger row of the accounts up to a day, oldest
// first.
func (r *DashboardRepository) PortfolioEntries(ctx context.Context, accounts AccountSet, through time.Time) ([]PortfolioEntry, error) {
	if err := storeNames(ctx, r.db, accounts); err != nil {
		return nil, err
	}
	return r.portfolioEntries(ctx, accounts, through, "TRUE", nil)
}

// PortfolioEntriesOf is PortfolioEntries for some holdings of the accounts. It is
// for sums: an entry that has no stored name yet is labelled with the bank's text.
func (r *DashboardRepository) PortfolioEntriesOf(ctx context.Context, accounts AccountSet, holdings AccountAssets, through time.Time) ([]PortfolioEntry, error) {
	only, args := holdings.where("t.account_id", "COALESCE(m.chosen_asset_id, t.asset_id)")
	return r.portfolioEntries(ctx, accounts, through, only, args)
}

func (r *DashboardRepository) portfolioEntries(ctx context.Context, accounts AccountSet, through time.Time, only string, onlyArgs []any) ([]PortfolioEntry, error) {
	join, err := ledgerDays(ctx, r.db, accounts)
	if err != nil {
		return nil, err
	}
	condition, value := accounts.where("t.user_id", "t.account_id")
	args := append([]any{model.KindOpeningBalance, value}, onlyArgs...)
	args = append(args, through.Format(time.DateOnly))
	var rows []PortfolioEntry
	err = r.db.WithContext(ctx).Raw(`
		SELECT * FROM (
			SELECT t.id, t.account_id, COALESCE(m.chosen_asset_id, t.asset_id) AS asset_id,
			       CASE WHEN t.kind = ? THEN
			            CASE WHEN began.amount IS NOT NULL THEN began.counts_from
			                 ELSE MIN(`+ledgerDaySQL+`) OVER (PARTITION BY t.account_id, t.asset_id) END
			            ELSE `+ledgerDaySQL+` END AS day,
			       CASE WHEN began.split THEN '`+model.KindFlow+`' ELSE t.kind END AS kind, `+ledgerAmountSQL+` AS amount,
			       CASE WHEN began.split THEN '`+model.StockSplitsCategorySlug+`' ELSE COALESCE(c.slug, '') END AS slug, COALESCE(parent.slug, '') AS parent_slug,
			       t.transfer_pair_id AS pair_id,
			       t.total_cost IS NOT NULL AS has_total_cost,
			       CASE WHEN began.split THEN 'Stock split' ELSE COALESCE(`+payeeName("t")+`, '') END AS label
			FROM transactions t `+join+payeeNameJoin("t")+`
			LEFT JOIN (`+AssetMatchesSQL+`) m ON m.account_id = t.account_id AND m.asset_id = t.asset_id
			LEFT JOIN categories c ON c.id = t.category_id
			LEFT JOIN categories parent ON parent.id = c.parent_id
			WHERE t.deleted_at IS NULL AND `+condition+` AND `+only+`
		) entries WHERE day <= ?::date AND amount <> 0
		ORDER BY day, id
	`, args...).Scan(&rows).Error
	for i := range rows {
		rows[i].Day = rows[i].Day.UTC()
	}
	return rows, err
}

// PortfolioPosition is what an account holds of an asset now, and what the bank
// or the ledger says it cost.
type PortfolioPosition struct {
	AccountID   int64
	AssetID     int64
	OwnerUserID int64
	Quantity    decimal.Decimal
	Unconfirmed bool
	// CostBasis is in CostCurrencyID, the owner's primary currency. When
	// UnitsDiffer the bank's cost is for another quantity than the ledger's.
	CostBasis      *decimal.Decimal
	CostCurrencyID int64
	UnitsDiffer    bool
	// Vesting split for the reported total held now.
	VestingTracked         bool
	VestedQuantity         decimal.Decimal
	UnvestedQuantity       decimal.Decimal
	UnknownVestingQuantity decimal.Decimal
	VestingState           string
	VestingReason          string
	AssetKind              string
	// Mapped marks a total made of the current reports that map to the asset.
	Mapped bool
}

// CountedQuantity is what valuation includes.
func (p PortfolioPosition) CountedQuantity() decimal.Decimal {
	if p.VestingTracked {
		return p.VestedQuantity
	}
	return p.Quantity
}

// VestingTimeline reads evidence for the accounts of a report.
func (r *DashboardRepository) VestingTimeline(ctx context.Context, accounts AccountSet) (VestingTimeline, error) {
	return LoadVestingTimeline(ctx, r.db, accounts)
}

// PortfolioPositions lists what the accounts hold now, zero quantities too.
func (r *DashboardRepository) PortfolioPositions(ctx context.Context, accounts AccountSet) ([]PortfolioPosition, error) {
	condition, value := accounts.where("p.user_id", "p.account_id")
	var rows []PortfolioPosition
	err := r.db.WithContext(ctx).Raw(`
		SELECT p.account_id, p.asset_id, p.user_id AS owner_user_id, p.quantity, p.cost_basis, p.units_differ, held.kind AS asset_kind, p.mapped,
		       owner.primary_currency_asset_id AS cost_currency_id, `+currentUnconfirmedSQL+` AS unconfirmed
		FROM `+currentPositionsSQL+`
		JOIN accounts a ON a.id = p.account_id AND a.user_id = p.user_id AND a.deleted_at IS NULL
		JOIN assets held ON held.id = p.asset_id
		JOIN users owner ON owner.id = p.user_id
		WHERE `+condition+`
		ORDER BY p.account_id, p.asset_id
	`, value).Scan(&rows).Error
	if err != nil {
		return rows, err
	}
	timeline, err := LoadVestingTimeline(ctx, r.db, accounts)
	if err != nil {
		return nil, err
	}
	at := time.Now().UTC()
	for i := range rows {
		p := &rows[i]
		stockPlan := timeline.StockPlan[p.AccountID] && p.AssetKind == model.AssetKindEquity
		split := timeline.Split(p.Quantity, p.AccountID, p.AssetID, stockPlan, at, p.Mapped)
		p.VestingTracked, p.VestedQuantity, p.UnvestedQuantity, p.UnknownVestingQuantity = split.Tracked, split.CountedQuantity, split.UnvestedQuantity, split.UnknownQuantity
		p.VestingState, p.VestingReason = split.State, split.Reason
	}
	return rows, nil
}

// Assets reads assets by ID.
func (r *DashboardRepository) Assets(ctx context.Context, ids []int64) (map[int64]model.Asset, error) {
	var rows []model.Asset
	if err := r.db.WithContext(ctx).Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]model.Asset, len(rows))
	for _, a := range rows {
		out[a.ID] = a
	}
	return out, nil
}

// CostSources are what the cost of a holding is worked out from.
func (r *DashboardRepository) CostSources() (TransactionRepository, PriceRepository) {
	return NewTransactionRepository(r.db), NewPriceRepository(r.db)
}

// DB returns the database handle so callers can read saved reports beside
// the cost sources.
func (r *DashboardRepository) DB() *gorm.DB { return r.db }
