package service

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

type HoldingSource struct {
	ActivityOnly  bool             `json:"activity_only,omitempty"`
	ActivityUnits *decimal.Decimal `json:"activity_units,omitempty"`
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
	// Vesting evidence from the current report, if any.
	VestedQuantity   *decimal.Decimal `json:"vested_quantity,omitempty"`
	UnvestedQuantity *decimal.Decimal `json:"unvested_quantity,omitempty"`
	UnknownQuantity  *decimal.Decimal `json:"unknown_vesting_quantity,omitempty"`
	VestedValue      *decimal.Decimal `json:"vested_value,omitempty"`
	VestingState     string           `json:"vesting_state,omitempty"`
	VestingReason    string           `json:"vesting_reason,omitempty"`
	StockPlan        bool             `json:"stock_plan,omitempty"`
	// Last confirmed split when this report lacks a complete state.
	LastVestedQuantity *decimal.Decimal `json:"last_vested_quantity,omitempty"`
	LastVestingAsOf    *time.Time       `json:"last_vesting_as_of,omitempty"`
	// TargetVesting is the split of all current sources of the same asset when
	// one statement explains their sum. It is shown once at the asset level.
	TargetVesting *HoldingVestingSummary `json:"target_vesting,omitempty" gorm:"-"`
	// TargetDifference is the group's owned reported units less the ledger,
	// with the same rule as reconciliation. It is set once on the group's
	// first source and stays nil when the owned part is unknown.
	TargetDifference *decimal.Decimal `json:"target_difference,omitempty" gorm:"-"`
	// MatchDifferences is, for a historical source, the difference each
	// reported asset would have after matching this source to it, keyed by
	// asset ID. A key with a null value means the owned part is unknown.
	MatchDifferences map[int64]*decimal.Decimal `json:"match_differences,omitempty" gorm:"-"`
}

type HoldingVestingSummary struct {
	VestedQuantity   *decimal.Decimal `json:"vested_quantity,omitempty"`
	UnvestedQuantity *decimal.Decimal `json:"unvested_quantity,omitempty"`
	UnknownQuantity  *decimal.Decimal `json:"unknown_vesting_quantity,omitempty"`
	VestedValue      *decimal.Decimal `json:"vested_value,omitempty"`
	VestingState     string           `json:"vesting_state,omitempty"`
	VestingReason    string           `json:"vesting_reason,omitempty"`
}

func summaryFromSplit(split repository.VestingSplit) *HoldingVestingSummary {
	vested, unvested, unknown := split.CountedQuantity, split.UnvestedQuantity, split.UnknownQuantity
	return &HoldingVestingSummary{
		VestedQuantity: &vested, UnvestedQuantity: &unvested, UnknownQuantity: &unknown,
		VestingState: split.State, VestingReason: split.Reason,
	}
}

// sourcesAddUpTo reports whether each source's own complete split already tells
// the asset's split, so there is nothing to replace.
func sourcesAddUpTo(sources []*HoldingSource, split repository.VestingSplit) bool {
	vested, unvested := decimal.Zero, decimal.Zero
	for _, s := range sources {
		if s.VestingState != model.VestingComplete || s.VestedQuantity == nil || s.UnvestedQuantity == nil {
			return false
		}
		vested, unvested = vested.Add(*s.VestedQuantity), unvested.Add(*s.UnvestedQuantity)
	}
	return vested.Equal(split.CountedQuantity) && unvested.Equal(split.UnvestedQuantity)
}

// clearVesting drops the bank's own split once other evidence replaces it.
func (s *HoldingSource) clearVesting() {
	s.VestingState, s.VestingReason = "", ""
	s.VestedQuantity, s.UnvestedQuantity, s.UnknownQuantity, s.VestedValue = nil, nil, nil, nil
	s.LastVestedQuantity, s.LastVestingAsOf = nil, nil
	s.Parts = clearPartsVesting(s.Parts)
}

func clearPartsVesting(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var parts []map[string]any
	if err := json.Unmarshal(raw, &parts); err != nil {
		return raw
	}
	changed := false
	for _, part := range parts {
		for _, key := range []string{"vested_quantity", "vested_value", "vesting_state", "vesting_reason"} {
			if _, ok := part[key]; ok {
				delete(part, key)
				changed = true
			}
		}
	}
	if !changed {
		return raw
	}
	out, err := json.Marshal(parts)
	if err != nil {
		return raw
	}
	return out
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
 h.chosen_asset_id,h.target_id,h.quantity,h.parts,p.quantity AS ledger,
 h.vested_quantity,h.unvested_quantity,h.unknown_quantity,h.vested_value,h.vesting_state,h.vesting_reason,h.stock_plan,
 h.confirmed_vested_quantity AS last_vested_quantity,h.confirmed_as_of AS last_vesting_as_of
 FROM (`+repository.HoldingLinksSQL+`) h
 LEFT JOIN positions p ON p.user_id=h.user_id AND p.account_id=h.account_id AND p.asset_id=h.target_id AND p.deleted_at IS NULL
 WHERE h.user_id=? AND h.account_id=? ORDER BY h.symbol,h.id`, userID, accountID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if source := &rows[i]; source.VestingState == "" || source.VestingState == model.VestingComplete {
			source.LastVestedQuantity, source.LastVestingAsOf = nil, nil
		}
	}
	var old []HoldingSource
	err = s.db.WithContext(ctx).Raw(`SELECT -asset_id AS id,symbol,asset_id AS automatic_id,chosen_asset_id,
 COALESCE(chosen_asset_id,asset_id) AS target_id,as_of,ledger AS activity_units,ledger,true AS activity_only,'[]'::jsonb AS parts
 FROM (`+repository.ActivityAssetsSQL+`) x WHERE user_id=? AND account_id=? ORDER BY asset_id`, userID, accountID).Scan(&old).Error
	if err != nil {
		return nil, err
	}
	for i := range rows {
		for _, past := range old {
			if past.ChosenAssetID != nil && rows[i].TargetID != nil && *past.ChosenAssetID == *rows[i].TargetID && past.ActivityUnits != nil {
				ledger := *past.ActivityUnits
				if rows[i].Ledger != nil {
					ledger = ledger.Add(*rows[i].Ledger)
				}
				rows[i].Ledger = &ledger
			}
		}
	}
	at := time.Now().UTC()
	vesting, vestingErr := loadReportedVesting(ctx, s.db, repository.Accounts(accountID))
	if vestingErr == nil {
		timeline := vesting.timeline
		hasStatement := func(assetID int64) bool {
			return slices.ContainsFunc(timeline.Records[repository.VestingKey{AccountID: accountID, AssetID: assetID}], func(r model.HoldingVestingEvidence) bool {
				return r.Source == model.VestingSourceStatement
			})
		}
		apply := func(dst *HoldingSource, split repository.VestingSplit) {
			vested, unvested, unknown := split.CountedQuantity, split.UnvestedQuantity, split.UnknownQuantity
			dst.clearVesting()
			dst.VestingState, dst.VestingReason = split.State, split.Reason
			dst.VestedQuantity, dst.UnvestedQuantity, dst.UnknownQuantity = &vested, &unvested, &unknown
		}
		positions, err := s.positionRepo.ListByAccountID(ctx, userID, accountID)
		if err != nil {
			return nil, err
		}
		byTarget := map[int64][]*HoldingSource{}
		for i := range rows {
			if row := &rows[i]; row.Quantity != nil && row.TargetID != nil && hasStatement(*row.TargetID) {
				byTarget[*row.TargetID] = append(byTarget[*row.TargetID], row)
			}
		}
		for targetID, members := range byTarget {
			total := decimal.Zero
			for _, row := range members {
				total = total.Add(*row.Quantity)
			}
			// Read the evidence the way the current holding does, so the newest
			// one wins in both places.
			mapped := slices.ContainsFunc(positions, func(p model.Position) bool { return p.AssetID == targetID && p.Mapped })
			split := timeline.Split(total, accountID, targetID, false, at, mapped)
			if !split.Tracked || split.State != model.VestingComplete || split.Reason != "" || sourcesAddUpTo(members, split) {
				continue
			}
			if len(members) == 1 {
				apply(members[0], split)
				continue
			}
			for _, row := range members {
				row.clearVesting()
			}
			members[0].TargetVesting = summaryFromSplit(split)
		}
		for i := range old {
			row := &old[i]
			if row.TargetID == nil || row.Ledger == nil || !hasStatement(*row.TargetID) {
				continue
			}
			split := timeline.Split(*row.Ledger, accountID, *row.TargetID, false, at, false)
			if split.Tracked {
				apply(row, split)
			}
		}
	}
	if vestingErr != nil {
		vesting = reportedVesting{kinds: map[int64]string{}}
	}
	// One difference per reported asset, from the sum of its current sources.
	type targetGroup struct {
		anchor   *HoldingSource
		quantity decimal.Decimal
		complete bool
	}
	groups := map[int64]*targetGroup{}
	for i := range rows {
		row := &rows[i]
		if row.TargetID == nil {
			continue
		}
		group := groups[*row.TargetID]
		if group == nil {
			group = &targetGroup{anchor: row, complete: true}
			groups[*row.TargetID] = group
		}
		if row.Quantity == nil {
			group.complete = false
			continue
		}
		group.quantity = group.quantity.Add(*row.Quantity)
	}
	for target, group := range groups {
		if !group.complete || group.anchor.Ledger == nil {
			continue
		}
		split := vesting.split(accountID, target, group.quantity, at)
		group.anchor.TargetDifference = vesting.ownedDifference(split, accountID, target, at, group.quantity, *group.anchor.Ledger)
	}
	for i := range old {
		row := &old[i]
		if row.ActivityUnits == nil {
			continue
		}
		for target, group := range groups {
			if !group.complete || group.anchor.Ledger == nil {
				continue
			}
			if row.MatchDifferences == nil {
				row.MatchDifferences = map[int64]*decimal.Decimal{}
			}
			projected := group.anchor.Ledger.Add(*row.ActivityUnits)
			split := vesting.split(accountID, target, group.quantity, at)
			row.MatchDifferences[target] = vesting.ownedDifference(split, accountID, target, at, group.quantity, projected)
		}
	}
	return append(rows, old...), nil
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
	if choice.ID < 0 {
		result := s.db.WithContext(ctx).Exec(`INSERT INTO activity_asset_choices(user_id,account_id,asset_id,chosen_asset_id)
 SELECT user_id,account_id,asset_id,NULLIF(CAST(@target AS bigint),0) FROM (`+repository.ActivityAssetsSQL+`) x
 WHERE user_id=@owner AND account_id=@account AND asset_id=@asset AND as_of=@asof
 AND chosen_asset_id IS NOT DISTINCT FROM CAST(@previous AS bigint)
 AND (CAST(@target AS bigint)=0 OR EXISTS (SELECT FROM (`+repository.HoldingLinksSQL+`) h
 WHERE h.account_id=x.account_id AND h.target_id=@target AND h.quantity IS NOT NULL))
 ON CONFLICT(user_id,account_id,asset_id) DO UPDATE SET chosen_asset_id=EXCLUDED.chosen_asset_id
 WHERE activity_asset_choices.chosen_asset_id IS NOT DISTINCT FROM CAST(@previous AS bigint)`, map[string]any{
			"owner": userID, "account": accountID, "asset": -choice.ID, "asof": choice.AsOf, "target": *choice.AssetID, "previous": choice.Previous})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrDifferenceChanged
		}
		return nil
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
