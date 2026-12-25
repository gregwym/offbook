package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// AssetStatus tells the preview whether an extracted symbol maps to an
// existing asset or will be created on commit (user-visible, never silent).
type AssetStatus string

const (
	AssetExisting AssetStatus = "existing"
	AssetNew      AssetStatus = "new"
)

// ReconcileEffect shows the difference that remains after the proposed postings.
type ReconcileEffect struct {
	// CurrentQuantity is the ledger fold the reported value is compared with
	// (for the cash asset it already includes this statement's new rows).
	CurrentQuantity decimal.Decimal `json:"current_quantity"`
	// Adjustment is the remaining difference, never a posting.
	Adjustment decimal.Decimal `json:"adjustment"`
	// Kind is "pending" for a difference or empty when the quantities agree.
	Kind string `json:"kind"`
}

// PositionPreview is one extracted holding as shown before commit.
type PositionPreview struct {
	Line        int              `json:"line"`
	Symbol      string           `json:"symbol"`
	Name        string           `json:"name,omitempty"`
	AssetKind   string           `json:"asset_kind"`
	Quantity    decimal.Decimal  `json:"quantity"`
	Price       *decimal.Decimal `json:"price,omitempty"`
	Value       *decimal.Decimal `json:"value,omitempty"`
	AsOf        time.Time        `json:"as_of"`
	Confidence  float64          `json:"confidence"`
	NeedsReview bool             `json:"needs_review"`
	Error       string           `json:"error,omitempty"`
	AssetStatus AssetStatus      `json:"asset_status,omitempty"`
	Effect      *ReconcileEffect `json:"effect,omitempty"`
}

// BalancePreview is the statement closing balance and its resulting effect on
// the account's cash asset.
type BalancePreview struct {
	Symbol   string          `json:"symbol"`
	Reported decimal.Decimal `json:"reported"`
	AsOf     time.Time       `json:"as_of"`
	Effect   ReconcileEffect `json:"effect"`
}

// WithStatementPositions wires what statement position/balance reconciliation
// needs: the DB handle (reconciliation + position upsert commit atomically)
// and the global assets table. Without it, extracted positions are ignored.
func (s *TransactionService) WithStatementPositions(db *gorm.DB, assets repository.AssetRepository) *TransactionService {
	s.db, s.assetRepo = db, assets
	return s
}

var positionAssetKinds = []string{
	model.AssetKindEquity, model.AssetKindFund, model.AssetKindCrypto,
	model.AssetKindBond, model.AssetKindOther, model.AssetKindCommodity,
}

// errAmbiguousAsset means a symbol names several assets and the statement does
// not say which kind. Only that row or holding is left out of the import.
var errAmbiguousAsset = errors.New("more than one asset uses this symbol; add its asset kind")

// errKindNeeded means a brokerage file names a symbol that only a coin uses so
// far. It may be that coin or a share.
var errKindNeeded = errors.New("this symbol is also a cryptocurrency; add an Asset kind column with equity or crypto")

// resolveBareSymbol finds the asset of a symbol whose file names no kind: what
// the account holds under it, else what this type of account holds.
func (s *TransactionService) resolveBareSymbol(ctx context.Context, account *model.Account, symbol string) (*model.Asset, error) {
	var held []model.Asset
	err := s.db.WithContext(ctx).Where("symbol = ? AND kind <> ?", symbol, model.AssetKindFiat).
		Where("id IN (SELECT asset_id FROM positions WHERE user_id = ? AND account_id = ? AND quantity <> 0 AND deleted_at IS NULL)", account.UserID, account.ID).
		Find(&held).Error
	if err != nil {
		return nil, err
	}
	switch {
	case len(held) == 1:
		return &held[0], nil
	case len(held) > 1:
		return nil, errAmbiguousAsset
	case account.AccountType == "crypto":
		return s.resolveAsset(ctx, symbol, model.AssetKindCrypto)
	}
	asset, err := s.resolveAsset(ctx, symbol, "")
	if err == nil && asset != nil && asset.Kind == model.AssetKindCrypto {
		return nil, errKindNeeded
	}
	return asset, err
}

// AbsentHolding is a holding of the account that a holdings export leaves out.
type AbsentHolding struct {
	Symbol   string          `json:"symbol"`
	Quantity decimal.Decimal `json:"quantity"`
	assetID  int64
}

// absentHoldings lists what the ledger held on the day of a holdings export and
// the export does not name. The owner says whether it was sold or the file is
// only a part of the account.
func (s *TransactionService) absentHoldings(ctx context.Context, account *model.Account, ext *ingestion.Extraction) ([]AbsentHolding, error) {
	if ext.HoldingsAt == nil {
		return nil, nil
	}
	var held []model.Asset
	err := s.db.WithContext(ctx).Where("kind <> ?", model.AssetKindFiat).
		Where("id IN (SELECT asset_id FROM positions WHERE user_id = ? AND account_id = ? AND deleted_at IS NULL)", account.UserID, account.ID).
		Order("symbol, id").Find(&held).Error
	if err != nil {
		return nil, err
	}
	var absent []AbsentHolding
	for _, asset := range held {
		// A line that could not be read or matched still names its holding.
		if slices.ContainsFunc(ext.Positions, func(p ingestion.ParsedPosition) bool {
			return p.Symbol == asset.Symbol && (p.AssetKind == "" || p.AssetKind == asset.Kind)
		}) {
			continue
		}
		quantity, err := s.repo.FoldQuantityThrough(ctx, account.UserID, account.ID, asset.ID, *ext.HoldingsAt)
		if err != nil {
			return nil, err
		}
		if !quantity.IsZero() {
			absent = append(absent, AbsentHolding{Symbol: asset.Symbol, Quantity: quantity, assetID: asset.ID})
		}
	}
	return absent, nil
}

// resolveAsset finds an existing non-fiat asset by symbol, preferring the
// extractor's proposed kind.
func (s *TransactionService) resolveAsset(ctx context.Context, symbol, proposedKind string) (*model.Asset, error) {
	kinds := positionAssetKinds
	if proposedKind != "" {
		kinds = []string{proposedKind}
	}
	var found *model.Asset
	for _, k := range kinds {
		a, err := s.assetRepo.GetBySymbolKind(ctx, symbol, k)
		if err == nil {
			if found != nil {
				return nil, errAmbiguousAsset
			}
			found = a
			continue
		}
		if !errors.Is(err, repository.ErrNotFound) {
			return nil, err
		}
	}
	return found, nil
}

func statementEffect(fold, reported decimal.Decimal) ReconcileEffect {
	e := ReconcileEffect{CurrentQuantity: fold, Adjustment: reported.Sub(fold)}
	if !e.Adjustment.IsZero() {
		e.Kind = "pending"
	}
	return e
}

// A brokerage account may be new or the statement may omit its holdings
// page. Any of these signals makes the generic closing balance ambiguous.
func (s *TransactionService) statementMayIncludeSecurities(ctx context.Context, account *model.Account, ext *ingestion.Extraction) (bool, error) {
	brokerage := model.IsPortfolioAccountType(account.AccountType)
	if brokerage || len(ext.Positions) > 0 {
		return true, nil
	}
	var held bool
	err := s.db.WithContext(ctx).Model(&model.Position{}).
		Joins("JOIN assets ON assets.id = positions.asset_id").
		Where("positions.user_id = ? AND positions.account_id = ? AND assets.kind <> ?", account.UserID, account.ID, model.AssetKindFiat).
		Select("true").Limit(1).Scan(&held).Error
	if err != nil {
		return false, fmt.Errorf("check for statement account holdings: %w", err)
	}
	return held, nil
}

// readPosition finds the asset a reported holding names. A holding that could
// not be read or matched carries the reason in Error.
func (s *TransactionService) readPosition(ctx context.Context, account *model.Account, p ingestion.ParsedPosition) (*model.Asset, PositionPreview, error) {
	pv := PositionPreview{
		Line: p.Line, Symbol: p.Symbol, Name: p.Name, AssetKind: p.AssetKind,
		Quantity: p.Quantity, Price: p.Price, Value: p.Value, AsOf: p.AsOf,
		Confidence: p.Confidence, Error: p.Err,
	}
	if !p.Valid() {
		return nil, pv, nil
	}
	var asset *model.Asset
	var err error
	if p.AssetKind == "" {
		asset, err = s.resolveBareSymbol(ctx, account, p.Symbol)
	} else {
		asset, err = s.resolveAsset(ctx, p.Symbol, p.AssetKind)
	}
	if errors.Is(err, errAmbiguousAsset) || errors.Is(err, errKindNeeded) {
		pv.Error = err.Error()
	} else if err != nil {
		return nil, pv, fmt.Errorf("resolve asset %s: %w", p.Symbol, err)
	}
	if asset != nil {
		pv.AssetKind = asset.Kind
	} else if pv.AssetKind == "" {
		pv.AssetKind = model.AssetKindEquity
		if account.AccountType == "crypto" {
			pv.AssetKind = model.AssetKindCrypto
		}
	}
	return asset, pv, nil
}

// previewPositions fills res.Positions / res.ClosingBalance without writing.
func (s *TransactionService) previewPositions(ctx context.Context, userID int64, account *model.Account, closing int64, ext *ingestion.Extraction, newRowSum decimal.Decimal, res *ImportResult) error {
	if s.assetRepo == nil {
		return nil
	}
	for _, p := range ext.Positions {
		asset, pv, err := s.readPosition(ctx, account, p)
		if err != nil {
			return err
		}
		if pv.Error == "" {
			fold, assetID := decimal.Zero, int64(0)
			pv.AssetStatus = AssetNew
			if asset != nil {
				pv.AssetStatus, assetID = AssetExisting, asset.ID
				if fold, err = s.repo.FoldQuantityThrough(ctx, userID, account.ID, assetID, p.AsOf); err != nil {
					return fmt.Errorf("fold %s: %w", p.Symbol, err)
				}
			}
			for _, row := range res.Rows {
				if row.Status == ImportNew && row.Symbol == p.Symbol && !beforeDay(p.AsOf, row.Date) {
					fold = fold.Add(row.Amount)
				}
			}
			eff := statementEffect(fold, p.Quantity)
			pv.Effect = &eff
			if p.Confidence < reviewConfidenceThreshold {
				pv.NeedsReview = true
				res.ReviewCount++
			}
		}
		res.Positions = append(res.Positions, pv)
	}
	var err error
	if res.Absent, err = s.absentHoldings(ctx, account, ext); err != nil {
		return fmt.Errorf("holdings left out of the file: %w", err)
	}
	if ext.ClosingBalance != nil && ext.ClosingBalanceAt != nil {
		cash, err := s.assetRepo.GetByID(ctx, closing)
		if err != nil {
			return fmt.Errorf("cash asset: %w", err)
		}
		// The closing balance is already the signed account value (negative
		// when owed, positive when a card or loan is in credit) — the extractor
		// contract — so it is the position quantity as-is (#670).
		reported := *ext.ClosingBalance
		entries, err := s.repo.ListByAccountAndAsset(ctx, userID, account.ID, cash.ID)
		if err != nil {
			return err
		}
		fold := closedLedger(entries, ext.ClosingBalanceAt.UTC().Format(time.DateOnly), nil)
		// This statement's new rows land in the cash fold before the balance
		// is reconciled, so the preview must include them.
		eff := statementEffect(fold.Add(newRowSum), reported)
		res.ClosingBalance = &BalancePreview{Symbol: cash.Symbol, Reported: reported, AsOf: *ext.ClosingBalanceAt, Effect: eff}
	}
	return nil
}

// Save dated observations without turning summaries into postings. Holdings
// left out are listed in res.Positions.
func (s *TransactionService) commitPositions(ctx context.Context, userID int64, account *model.Account, closing int64, ext *ingestion.Extraction, res *ImportResult, jobID *int64) error {
	if s.assetRepo == nil || s.db == nil {
		return nil
	}
	type target struct {
		assetID  int64
		quantity decimal.Decimal
		asOf     time.Time
	}
	var targets []target
	for _, p := range ext.Positions {
		asset, pv, err := s.readPosition(ctx, account, p)
		if err != nil {
			return err
		}
		if pv.Error != "" {
			res.Positions = append(res.Positions, pv)
			continue
		}
		if asset == nil {
			display := p.Name
			if display == "" {
				display = p.Symbol
			}
			if asset, err = s.assetRepo.EnsureBySymbolKind(ctx, p.Symbol, pv.AssetKind, display); err != nil {
				return fmt.Errorf("ensure asset %s: %w", p.Symbol, err)
			}
		}
		targets = append(targets, target{asset.ID, p.Quantity, p.AsOf})
	}
	if s.review.AbsentSold {
		absent, err := s.absentHoldings(ctx, account, ext)
		if err != nil {
			return fmt.Errorf("holdings left out of the file: %w", err)
		}
		for _, h := range absent {
			targets = append(targets, target{h.assetID, decimal.Zero, *ext.HoldingsAt})
		}
	}
	if ext.ClosingBalance != nil && ext.ClosingBalanceAt != nil {
		targets = append(targets, target{
			closing,
			*ext.ClosingBalance, // signed account value, as in previewPositions
			*ext.ClosingBalanceAt,
		})
	}
	if len(targets) == 0 {
		return nil
	}
	obs := repository.NewBalanceObservationRepository(s.db)
	for _, t := range targets {
		kind := "position"
		if t.assetID == closing {
			kind = "closing"
		}
		if err := obs.Insert(ctx, &model.AccountBalanceObservation{UserID: userID, AccountID: account.ID, AssetID: t.assetID, AsOf: t.asOf, Source: "statement", ReportKind: kind, ObservedQuantity: t.quantity, ImportJobID: jobID}); err != nil {
			return err
		}
		if err := s.refreshPosition(ctx, userID, account.ID, t.assetID); err != nil {
			return err
		}
	}
	res.PositionsReconciled += len(targets)
	return nil
}
