package repository

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// BalanceObservationRepository is the append-only writer/reader for the
// account_balance_observations audit log (ADR-0017). Observations are never
// mutated or deleted; they record what a sync source reported over time.
type BalanceObservationRepository interface {
	LatestDifferences(ctx context.Context, userID int64) ([]BalanceDifference, error)
	Insert(ctx context.Context, o *model.AccountBalanceObservation) error
	// ListByAccountAsset returns observations for (account, asset), newest
	// first. Used for audit/debugging the reconciliation trail.
	ListByAccountAsset(ctx context.Context, userID, accountID, assetID int64) ([]model.AccountBalanceObservation, error)
	// LatestPerAccount returns the single most-recent observation (by as_of,
	// tie-broken by id) for every shown account_id the user has at least one
	// observation for. Powers the per-account "as of" provenance surfaced on
	// the accounts API (#369) — an account can hold several assets, but the
	// UI only needs one freshness signal per account.
	LatestPerAccount(ctx context.Context, userID int64) ([]model.AccountBalanceObservation, error)
	// ListByAccount returns every observation for the account across all its
	// assets, newest first — the per-account reconciliation view's (#370)
	// observation-history half.
	ListByAccount(ctx context.Context, userID, accountID int64) ([]model.AccountBalanceObservation, error)
	// DeleteByImportJob removes the observations a statement import recorded.
	// This is the one deliberate exception to append-only: undoing the import
	// reverses the ledger rows, so the balance claim they anchored no longer
	// holds (#483).
	DeleteByImportJob(ctx context.Context, userID, jobID int64) error
	// OpenCardDifferences compares the newest report on each of these cards
	// with the ledger of that day, where the bank and not a statement or the
	// owner made that report.
	OpenCardDifferences(ctx context.Context, userID int64, accounts []int64) ([]BalanceDifference, error)
}

type balanceObservationRepo struct {
	db *gorm.DB
}

func NewBalanceObservationRepository(db *gorm.DB) BalanceObservationRepository {
	return &balanceObservationRepo{db: db}
}

func (r *balanceObservationRepo) Insert(ctx context.Context, o *model.AccountBalanceObservation) error {
	return r.db.WithContext(ctx).Create(o).Error
}

func (r *balanceObservationRepo) ListByAccountAsset(ctx context.Context, userID, accountID, assetID int64) ([]model.AccountBalanceObservation, error) {
	var out []model.AccountBalanceObservation
	if err := r.db.WithContext(ctx).
		Where("user_id = ? AND account_id = ? AND asset_id = ?", userID, accountID, assetID).
		Order("as_of DESC, id DESC").
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *balanceObservationRepo) ListByAccount(ctx context.Context, userID, accountID int64) ([]model.AccountBalanceObservation, error) {
	var out []model.AccountBalanceObservation
	if err := r.db.WithContext(ctx).
		Where("user_id = ? AND account_id = ?", userID, accountID).
		Order("as_of DESC, id DESC").
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *balanceObservationRepo) LatestPerAccount(ctx context.Context, userID int64) ([]model.AccountBalanceObservation, error) {
	own, value := ShownAccounts(userID).where("user_id", "account_id")
	var out []model.AccountBalanceObservation
	if err := r.db.WithContext(ctx).
		Raw(`SELECT DISTINCT ON (account_id) *
			FROM account_balance_observations
			WHERE `+own+` AND card_resolution IS NULL
			  AND (source='plaid' OR NOT EXISTS (
			    SELECT FROM accounts a WHERE a.id=account_balance_observations.account_id
			      AND a.account_type='credit_card' AND (a.plaid_item_id IS NOT NULL OR a.plaid_account_id IS NOT NULL)
			  ))
			ORDER BY account_id, as_of DESC, id DESC`, value).
		Scan(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *balanceObservationRepo) DeleteByImportJob(ctx context.Context, userID, jobID int64) error {
	return r.db.WithContext(ctx).
		Where("user_id = ? AND import_job_id = ?", userID, jobID).
		Delete(&model.AccountBalanceObservation{}).Error
}

// Compare only the newest report per asset, including every opening and
// movements through the report's UTC day, just like FoldQuantityThrough. The
// ledger of a cash account follows its statements, so they never differ. A
// linked card is compared as in service.comparedReport. An asset with vesting
// evidence is listed even when the totals agree: its awards still need a look.
type BalanceDifference struct {
	AccountID, AssetID int64
	AsOf               time.Time
	Observed           decimal.Decimal
	Delta              decimal.Decimal
}

func (r *balanceObservationRepo) LatestDifferences(ctx context.Context, userID int64) ([]BalanceDifference, error) {
	own, value := ShownAccounts(userID).where("o.user_id", "o.account_id")
	var differences []BalanceDifference
	err := r.db.WithContext(ctx).Raw(`WITH reports AS (
 SELECT o.*, a.account_type NOT IN ('investment','crypto') AND o.source='statement' AS settled,
  a.account_type='credit_card' AND (a.plaid_item_id IS NOT NULL OR a.plaid_account_id IS NOT NULL) AS linked_card
 FROM account_balance_observations o JOIN accounts a ON a.id=o.account_id WHERE `+own+` AND a.account_type <> 'fixed_asset'
 ), newest AS (
 SELECT DISTINCT ON (account_id,asset_id) * FROM reports
 WHERE NOT linked_card OR source='manual' OR settled
 ORDER BY account_id,asset_id,as_of DESC,id DESC
 ), latest AS (
 SELECT * FROM newest n WHERE NOT settled AND (NOT linked_card OR NOT EXISTS (
  SELECT 1 FROM transactions t WHERE t.caused_by_observation_id=n.id AND t.deleted_at IS NULL))
 )
 SELECT o.account_id,o.asset_id,o.as_of,o.observed_quantity AS observed,o.observed_quantity-COALESCE(SUM(t.amount),0) AS delta
 FROM latest o LEFT JOIN transactions t ON t.user_id=o.user_id AND t.account_id=o.account_id AND t.asset_id=o.asset_id
 AND t.deleted_at IS NULL AND (t.kind='opening_balance' OR t.transaction_date <= (o.as_of AT TIME ZONE 'UTC')::date)
 GROUP BY o.account_id,o.asset_id,o.as_of,o.observed_quantity
 HAVING o.observed_quantity <> COALESCE(SUM(t.amount),0)
  OR EXISTS (SELECT 1 FROM holding_vesting_evidence v WHERE v.account_id=o.account_id AND v.asset_id=o.asset_id)`, value).Scan(&differences).Error
	return differences, err
}

func (r *balanceObservationRepo) OpenCardDifferences(ctx context.Context, userID int64, accounts []int64) ([]BalanceDifference, error) {
	var differences []BalanceDifference
	err := r.db.WithContext(ctx).Raw(`WITH latest AS (
 SELECT DISTINCT ON (o.account_id) o.* FROM account_balance_observations o JOIN accounts a ON a.id=o.account_id AND a.primary_quote_asset_id=o.asset_id
 WHERE o.user_id=? AND o.account_id IN ? AND o.report_kind IS DISTINCT FROM 'opening'
 ORDER BY o.account_id,o.as_of DESC,o.id DESC
 )
 SELECT o.account_id,o.asset_id,o.observed_quantity-COALESCE(SUM(t.amount),0) AS delta
 FROM latest o LEFT JOIN transactions t ON t.user_id=o.user_id AND t.account_id=o.account_id AND t.asset_id=o.asset_id
 AND t.deleted_at IS NULL AND (t.kind='opening_balance' OR t.transaction_date <= (o.as_of AT TIME ZONE 'UTC')::date)
 WHERE o.source NOT IN ('statement','manual')
 GROUP BY o.account_id,o.asset_id,o.observed_quantity
 HAVING o.observed_quantity <> COALESCE(SUM(t.amount),0)`, userID, accounts).Scan(&differences).Error
	return differences, err
}
