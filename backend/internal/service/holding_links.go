package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

type HoldingSource struct {
	SecurityName  string           `json:"security_name,omitempty"`
	ID            int64            `json:"id"`
	Symbol        string           `json:"symbol"`
	AsOf          time.Time        `json:"as_of"`
	AutomaticID   *int64           `json:"automatic_id"`
	ChosenAssetID *int64           `json:"chosen_asset_id"`
	TargetID      *int64           `json:"target_id"`
	Quantity      *decimal.Decimal `json:"quantity"`
	Ledger        *decimal.Decimal `json:"ledger"`
	Parts         json.RawMessage  `json:"parts" gorm:"type:jsonb"`
}

// Only the owner web page exposes the breakdown and editing handles.
func (s *AccountService) OwnerDetail(ctx context.Context, userID, id int64) (*AccountResponse, error) {
	account, err := s.GetResponse(ctx, userID, id)
	if err != nil || !model.IsPortfolioAccountType(account.AccountType) {
		return account, err
	}
	account.HoldingSources, err = s.holdingSources(ctx, userID, id)
	return account, err
}

func (s *AccountService) holdingSources(ctx context.Context, userID, accountID int64) ([]HoldingSource, error) {
	var rows []HoldingSource
	if s.db == nil {
		return nil, nil
	}
	err := s.db.WithContext(ctx).Raw(`
 SELECT h.id,h.symbol,h.security_name,h.as_of,CASE WHEN NOT h.ambiguous THEN h.source_asset_id END AS automatic_id,
 h.chosen_asset_id,h.target_id,h.quantity,h.parts,p.quantity AS ledger
 FROM (`+repository.HoldingLinksSQL+`) h
 LEFT JOIN positions p ON p.user_id=h.user_id AND p.account_id=h.account_id AND p.asset_id=h.target_id AND p.deleted_at IS NULL
 WHERE h.user_id=? AND h.account_id=? ORDER BY h.symbol,h.id`, userID, accountID).Scan(&rows).Error
	return rows, err
}

type HoldingChoice struct {
	ID       int64     `json:"id" binding:"required"`
	AsOf     time.Time `json:"as_of" binding:"required"`
	Previous *int64    `json:"previous"`
	AssetID  *int64    `json:"asset_id" binding:"required"`
}

// Zero clears the override. Match the decision and snapshot the owner saw.
func (s *AccountService) ChooseHolding(ctx context.Context, userID, accountID int64, choice HoldingChoice) error {
	if choice.AssetID == nil || *choice.AssetID < 0 {
		return ErrInvalidAccount
	}
	if *choice.AssetID > 0 {
		if asset, err := s.assetRepo.GetByID(ctx, *choice.AssetID); err != nil || asset.Kind == model.AssetKindFiat {
			return ErrInvalidAccount
		}
	}
	result := s.db.WithContext(ctx).Exec(`UPDATE plaid_holding_links SET chosen_asset_id=NULLIF(?::bigint,0)
 WHERE id IN (SELECT id FROM (`+repository.HoldingLinksSQL+`) h WHERE h.user_id=? AND h.account_id=? AND h.id=?)
 AND present AND as_of=? AND chosen_asset_id IS NOT DISTINCT FROM ?`,
		*choice.AssetID, userID, accountID, choice.ID, choice.AsOf, choice.Previous)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrDifferenceChanged
	}
	return nil
}
