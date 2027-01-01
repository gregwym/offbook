package repository

import (
	"context"
	"errors"
	"time"

	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// PriceRepository is the data-access contract for the prices time series.
// Prices are global (not user-scoped) — they describe market observations,
// not holdings. Append-only: prices are never mutated, only inserted.
type PriceRepository interface {
	// LatestPriceAt returns the most recent price for (assetID quoted in
	// quoteAssetID) at or before asOf. Returns ErrNotFound when no row
	// matches.
	LatestPriceAt(ctx context.Context, assetID, quoteAssetID int64, asOf time.Time) (*model.Price, error)

	// LatestDates maps each asset to its newest price date, in any currency.
	// Assets without a price are absent.
	LatestDates(ctx context.Context, assetIDs []int64) (map[int64]time.Time, error)

	// ListHistory returns prices for (assetID, quoteAssetID) ordered by
	// as_of ASC, within [from, to). When two share an as_of, the one
	// LatestPriceAt picks comes last. Used by the net-worth trend chart.
	ListHistory(ctx context.Context, assetID, quoteAssetID int64, from, to time.Time) ([]model.Price, error)

	// HistoryThrough returns every price for (assetID, quoteAssetID) at or
	// before asOf, oldest first, so a cost walk can answer each row's close
	// from one query (#1261).
	HistoryThrough(ctx context.Context, assetID, quoteAssetID int64, asOf time.Time) ([]model.Price, error)

	// Insert appends one price observation, idempotently. The unique index
	// uq_prices_asset_quote_asof_source keys on
	// (asset_id, quote_asset_id, as_of, source), so re-ingesting the same
	// observation upserts the price in place rather than duplicating the row.
	// The same (asset, quote, as_of) may still come from multiple sources —
	// those don't conflict.
	Insert(ctx context.Context, p *model.Price) error
	// InsertCloses adds daily closes and returns how many were new.
	InsertCloses(ctx context.Context, rows []model.Price) (int64, error)
	// SaveSplits saves the days on which splits of an asset took effect, and
	// their ratios.
	SaveSplits(ctx context.Context, rows []model.StockSplit) error
}

type priceRepo struct {
	db *gorm.DB
}

func NewPriceRepository(db *gorm.DB) PriceRepository {
	return &priceRepo{db: db}
}

func (r *priceRepo) LatestPriceAt(ctx context.Context, assetID, quoteAssetID int64, asOf time.Time) (*model.Price, error) {
	var p model.Price
	if err := r.db.WithContext(ctx).
		Where("asset_id = ? AND quote_asset_id = ? AND as_of <= ?", assetID, quoteAssetID, asOf).
		Order("as_of DESC").
		First(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &p, nil
}

func (r *priceRepo) LatestDates(ctx context.Context, assetIDs []int64) (map[int64]time.Time, error) {
	var rows []struct {
		AssetID int64
		AsOf    time.Time
	}
	if err := r.db.WithContext(ctx).Model(&model.Price{}).
		Select("asset_id, MAX(as_of) AS as_of").
		Where("asset_id IN ?", assetIDs).
		Group("asset_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]time.Time, len(rows))
	for _, row := range rows {
		out[row.AssetID] = row.AsOf
	}
	return out, nil
}

func (r *priceRepo) ListHistory(ctx context.Context, assetID, quoteAssetID int64, from, to time.Time) ([]model.Price, error) {
	var rows []model.Price
	if err := r.db.WithContext(ctx).
		Where("asset_id = ? AND quote_asset_id = ? AND as_of >= ? AND as_of < ?", assetID, quoteAssetID, from, to).
		Order("as_of ASC, id DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *priceRepo) HistoryThrough(ctx context.Context, assetID, quoteAssetID int64, asOf time.Time) ([]model.Price, error) {
	var rows []model.Price
	err := r.db.WithContext(ctx).
		Where("asset_id = ? AND quote_asset_id = ? AND as_of <= ?", assetID, quoteAssetID, asOf).
		Order("as_of ASC, id ASC").
		Find(&rows).Error
	return rows, err
}

// PricePair is one market pair to read prices for.
type PricePair struct {
	AssetID      int64
	QuoteAssetID int64
}

// PriceAtQuery asks for the latest price of one pair at or before AsOf.
type PriceAtQuery struct {
	PricePair
	AsOf time.Time
}

// PricesForRange reads every price of the pairs within [from, to], plus the
// latest price of each pair before from so a lookup at the start of the span
// still carries the last close forward. All pairs are read in one statement.
// Rows are ordered as ListHistory orders them: as_of ASC, id DESC.
func PricesForRange(ctx context.Context, db *gorm.DB, pairs []PricePair, from, to time.Time) ([]model.Price, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	assets := make([]int64, len(pairs))
	quotes := make([]int64, len(pairs))
	for i, p := range pairs {
		assets[i], quotes[i] = p.AssetID, p.QuoteAssetID
	}
	var rows []model.Price
	err := db.WithContext(ctx).Raw(`
		WITH pairs AS (
			SELECT * FROM unnest(?::bigint[], ?::bigint[]) AS p(asset_id, quote_asset_id)
		), in_range AS (
			SELECT p.* FROM prices p
			JOIN pairs q ON q.asset_id = p.asset_id AND q.quote_asset_id = p.quote_asset_id
			WHERE p.as_of >= ? AND p.as_of <= ?
		), prior AS (
			SELECT p.* FROM pairs q
			CROSS JOIN LATERAL (
				SELECT * FROM prices p
				WHERE p.asset_id = q.asset_id AND p.quote_asset_id = q.quote_asset_id AND p.as_of < ?
				ORDER BY p.as_of DESC, p.id ASC
				LIMIT 1
			) p
		)
		SELECT * FROM (SELECT * FROM in_range UNION ALL SELECT * FROM prior) prices
		ORDER BY asset_id, quote_asset_id, as_of ASC, id DESC
	`, pq.Array(assets), pq.Array(quotes), from, to, from).Scan(&rows).Error
	return rows, err
}

// PricesAt reads the latest price at or before AsOf for each query in one
// statement. newestTie keeps the latest inserted row on equal timestamps
// (the cost walk reads HISTORY_THROUGH in id ASC order), otherwise the oldest
// one is kept (the order ListHistory and ForSeries use).
func PricesAt(ctx context.Context, db *gorm.DB, queries []PriceAtQuery, newestTie bool) ([]model.Price, error) {
	if len(queries) == 0 {
		return nil, nil
	}
	assets := make([]int64, len(queries))
	quotes := make([]int64, len(queries))
	asOfs := make([]time.Time, len(queries))
	for i, q := range queries {
		assets[i], quotes[i], asOfs[i] = q.AssetID, q.QuoteAssetID, q.AsOf
	}
	tie := "ASC"
	if newestTie {
		tie = "DESC"
	}
	var rows []model.Price
	err := db.WithContext(ctx).Raw(`
		SELECT p.* FROM unnest(?::bigint[], ?::bigint[], ?::timestamptz[]) AS q(asset_id, quote_asset_id, as_of)
		CROSS JOIN LATERAL (
			SELECT * FROM prices p
			WHERE p.asset_id = q.asset_id AND p.quote_asset_id = q.quote_asset_id AND p.as_of <= q.as_of
			ORDER BY p.as_of DESC, p.id `+tie+`
			LIMIT 1
		) p
	`, pq.Array(assets), pq.Array(quotes), pq.Array(asOfs)).Scan(&rows).Error
	return rows, err
}

// BankPricesAt reads the newest price that a bank gave for each query, no older
// than within. A query without one is absent.
func BankPricesAt(ctx context.Context, db *gorm.DB, queries []PriceAtQuery, within time.Duration) (map[PriceAtQuery]decimal.Decimal, error) {
	out := make(map[PriceAtQuery]decimal.Decimal, len(queries))
	if len(queries) == 0 {
		return out, nil
	}
	assets, quotes := make([]int64, len(queries)), make([]int64, len(queries))
	from, until := make([]time.Time, len(queries)), make([]time.Time, len(queries))
	for i, q := range queries {
		assets[i], quotes[i], from[i], until[i] = q.AssetID, q.QuoteAssetID, q.AsOf.Add(-within), q.AsOf
	}
	var rows []struct {
		N     int
		Price decimal.Decimal
	}
	if err := db.WithContext(ctx).Raw(`
		SELECT q.n, p.price FROM unnest(?::bigint[], ?::bigint[], ?::timestamptz[], ?::timestamptz[]) WITH ORDINALITY AS q(asset_id, quote_asset_id, since, until, n)
		CROSS JOIN LATERAL (
			SELECT price FROM prices p
			WHERE p.asset_id = q.asset_id AND p.quote_asset_id = q.quote_asset_id AND p.source = 'plaid' AND p.as_of BETWEEN q.since AND q.until
			ORDER BY p.as_of DESC LIMIT 1
		) p`, pq.Array(assets), pq.Array(quotes), pq.Array(from), pq.Array(until)).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[queries[row.N-1]] = row.Price
	}
	return out, nil
}

func (r *priceRepo) Insert(ctx context.Context, p *model.Price) error {
	// Idempotent on the unique key (asset_id, quote_asset_id, as_of, source):
	// a re-ingest from the same source updates the price in place. Multiple
	// sources for the same instant remain distinct rows.
	return r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "asset_id"}, {Name: "quote_asset_id"},
				{Name: "as_of"}, {Name: "source"},
			},
			DoUpdates: clause.AssignmentColumns([]string{"price"}),
		}).
		Create(p).Error
}

func (r *priceRepo) InsertCloses(ctx context.Context, rows []model.Price) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	result := r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&rows, 1000)
	return result.RowsAffected, result.Error
}

func (r *priceRepo) SaveSplits(ctx context.Context, rows []model.StockSplit) error {
	if len(rows) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "asset_id"}, {Name: "effective_on"}},
		DoUpdates: clause.AssignmentColumns([]string{"units_after", "units_before"}),
	}).Create(&rows).Error
}
