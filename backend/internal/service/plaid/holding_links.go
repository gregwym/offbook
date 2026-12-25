package plaid

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// The security is stable across reordering. Quantities are evidence for this
// response only, never identifiers or inputs to a later response.
type holdingLink struct {
	AccountID     int64
	PlaidItemID   int64
	SecurityID    string
	Symbol        string
	SecurityName  string
	SourceAssetID int64
	Ambiguous     bool
	AsOf          time.Time
	Present       bool
	Quantity      *decimal.Decimal
	Parts         []holdingPart `gorm:"type:jsonb;serializer:json"`
}

func (holdingLink) TableName() string { return "plaid_holding_links" }

type holdingPart struct {
	Quantity *decimal.Decimal `json:"quantity"`
	// What these units cost in the owner's primary currency, absent when unknown.
	Cost   *decimal.Decimal `json:"cost,omitempty"`
	Reason string           `json:"reason,omitempty"`
}

type holdingGroup struct {
	ambiguous                  bool
	conflict, quantitiesDiffer bool
	rows                       []PlaidHolding
	parts                      []holdingPart
	quantity                   *decimal.Decimal
	price                      decimal.Decimal
}

// A ticker alone cannot establish identity across security IDs.
func sameInstrument(a, b PlaidSecurity) bool {
	if a.IsoCurrencyCode != b.IsoCurrencyCode || a.Type != b.Type {
		return false
	}
	isin := a.ISIN != "" && b.ISIN != ""
	cusip := a.CUSIP != "" && b.CUSIP != ""
	return (isin || cusip) && (!isin || a.ISIN == b.ISIN) && (!cusip || a.CUSIP == b.CUSIP)
}

func groupHoldings(rows []PlaidHolding, primary string) map[investmentSecurityKey]*holdingGroup {
	groups := make(map[investmentSecurityKey]*holdingGroup)
	for _, row := range rows {
		k := investmentSecurityKey{row.PlaidAccountID, row.PlaidSecurityID}
		if groups[k] == nil {
			groups[k] = &holdingGroup{}
		}
		groups[k].rows = append(groups[k].rows, row)
	}
	for _, g := range groups {
		g.measure(primary)
	}
	return groups
}

func (g *holdingGroup) measure(primary string) {
	type signature struct {
		quantity, price, value, cost, currency, details string
		missingValue, missingCost                       bool
	}
	seen := map[signature]bool{}
	var indices []int
	var qty, value decimal.Decimal
	currency := g.rows[0].IsoCurrencyCode
	priced, known := true, true
	g.parts = make([]holdingPart, len(g.rows))
	for i, r := range g.rows {
		if r.MissingQuantity {
			known = false
			g.conflict = true
			continue
		}
		g.parts[i].Quantity = &r.Quantity
		if !r.MissingCost && (r.CostBasis.IsZero() || r.IsoCurrencyCode == primary) {
			g.parts[i].Cost = &r.CostBasis
		}
		k := signature{r.Quantity.String(), r.InstitutionPrice.String(), r.InstitutionValue.String(), r.CostBasis.String(), r.IsoCurrencyCode, r.details, r.MissingValue, r.MissingCost}
		if seen[k] {
			g.parts[i].Reason = "duplicate"
			continue
		}
		seen[k] = true
		if len(indices) > 0 {
			g.conflict = true
			if !r.Quantity.Equal(g.rows[indices[0]].Quantity) {
				g.quantitiesDiffer = true
			}
		}
		if currency != r.IsoCurrencyCode {
			known = false
		}
		indices = append(indices, i)
		qty = qty.Add(r.Quantity)
		value = value.Add(r.InstitutionValue)
		priced = priced && !r.MissingValue
	}
	if !known {
		return
	}
	// A total has to explain the entire remaining breakdown in both
	// units and money within ONE source, before any owner mapping.
	if len(indices) >= 3 && priced && !qty.IsZero() {
		for _, i := range indices {
			row := g.rows[i]
			if row.Quantity.Equal(qty.Sub(row.Quantity)) && row.InstitutionValue.Equal(value.Sub(row.InstitutionValue)) {
				qty, value = row.Quantity, row.InstitutionValue
				g.parts[i].Reason = "total"
				for _, j := range indices {
					if j != i {
						g.parts[j].Reason = "included"
					}
				}
				break
			}
		}
	}
	g.quantity = &qty
	if priced && !qty.IsZero() {
		g.price = value.DivRound(qty, 18)
	}
	if !priced {
		g.price = g.rows[0].InstitutionPrice
		for _, i := range indices {
			if !g.price.Equal(g.rows[i].InstitutionPrice) {
				g.price = decimal.Zero
				break
			}
		}
	}
	if !g.price.IsPositive() {
		g.price = decimal.Zero
	}
}

// Save a fresh set for each returned account. A missing source retains its
// owner's choice, but cannot contribute its old units to a new snapshot.
func storeHoldingLinks(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, accounts map[string]accountRef, snapshot HoldingsResult, groups map[investmentSecurityKey]*holdingGroup, securities map[string]PlaidSecurity, assets map[investmentSecurityKey]int64, asOf time.Time) error {
	byAccount := make(map[string][]holdingLink)
	for id, b := range snapshot.PortfolioBalances {
		if b.confirmedEmpty() {
			byAccount[id] = nil
		}
	}
	for k, g := range groups {
		ref := accounts[k.accountID]
		sec := securities[k.securityID]
		id := assets[k]
		if ref.ID == 0 || id == 0 {
			continue
		}
		if _, ok := byAccount[k.accountID]; !ok {
			byAccount[k.accountID] = nil
		}
		if SecurityKind(sec.Type, sec.IsCashEquivalent) == model.AssetKindFiat || k.securityID == "" {
			continue
		}
		byAccount[k.accountID] = append(byAccount[k.accountID], holdingLink{
			AccountID: ref.ID, PlaidItemID: item.ID, SecurityID: k.securityID, Symbol: SecuritySymbol(sec), SecurityName: sec.Name, SourceAssetID: id,
			Ambiguous: g.ambiguous, AsOf: asOf, Present: true, Quantity: g.quantity, Parts: g.parts,
		})
	}
	for account, rows := range byAccount {
		id := accounts[account].ID
		if id == 0 {
			if err := tx.WithContext(ctx).Model(&model.Account{}).Select("id").Where("user_id=? AND plaid_item_id=? AND plaid_account_id=?", item.UserID, item.PlaidItemID, account).Scan(&id).Error; err != nil {
				return err
			}
			if id == 0 {
				continue
			}
		}
		var newer bool
		if err := tx.WithContext(ctx).Raw("SELECT EXISTS(SELECT 1 FROM plaid_holding_links WHERE account_id=? AND as_of>?)", id, asOf).Scan(&newer).Error; err != nil {
			return err
		}
		if newer {
			continue
		}
		if err := tx.WithContext(ctx).Model(&holdingLink{}).Where("account_id=? AND present", id).Updates(map[string]any{"present": false, "as_of": asOf, "quantity": nil, "parts": "[]"}).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			continue
		}
		if err := tx.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "account_id"}, {Name: "security_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"plaid_item_id", "symbol", "security_name", "source_asset_id", "ambiguous", "as_of", "present", "quantity", "parts"}),
		}).Create(&rows).Error; err != nil {
			return err
		}
	}
	return nil
}
