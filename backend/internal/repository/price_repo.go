package repository

import (
	"context"
	"errors"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
	// InsertSplits adds the days on which splits of an asset took effect.
	InsertSplits(ctx context.Context, rows []model.StockSplit) error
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

func (r *priceRepo) InsertSplits(ctx context.Context, rows []model.StockSplit) error {
	if len(rows) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
}
