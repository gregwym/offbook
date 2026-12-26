package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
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

// ImportAssetPreview is one security named by a statement, shown before
// commit so the owner can confirm or change an unmatched symbol.
type ImportAssetPreview struct {
	Source            string      `json:"source"`
	Symbol            string      `json:"symbol"`
	Name              string      `json:"name,omitempty"`
	AssetStatus       AssetStatus `json:"asset_status,omitempty"`
	InAccount         bool        `json:"in_account,omitempty"`
	NeedsConfirmation bool        `json:"needs_confirmation,omitempty"`
}

// AccountAssetChoice is a holding in the destination account offered when an
// extracted symbol does not match one by itself.
type AccountAssetChoice struct {
	Symbol string `json:"symbol"`
	Name   string `json:"name,omitempty"`
}

var assetNameSuffixes = map[string]bool{
	"inc": true, "incorporated": true, "corp": true, "corporation": true,
	"co": true, "company": true, "ltd": true, "limited": true, "plc": true,
	"holdings": true, "holding": true, "group": true, "the": true,
	"class": true, "common": true, "stock": true, "shares": true,
}

func normalizeAssetText(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			space = false
		default:
			if !space {
				b.WriteByte(' ')
				space = true
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func assetNameKeys(s string) []string {
	norm := normalizeAssetText(s)
	if norm == "" {
		return nil
	}
	keys := []string{norm}
	fields := strings.Fields(norm)
	for len(fields) > 1 && assetNameSuffixes[fields[len(fields)-1]] {
		fields = fields[:len(fields)-1]
	}
	if len(fields) > 1 && fields[0] == "the" {
		fields = fields[1:]
	}
	if stripped := strings.Join(fields, " "); stripped != "" && stripped != norm {
		keys = append(keys, stripped)
	}
	return keys
}

func assetMatchesName(a model.Asset, nameKeys []string) bool {
	if len(nameKeys) == 0 {
		return false
	}
	keys := assetNameKeys(a.Symbol)
	if a.DisplayName != nil {
		keys = append(keys, assetNameKeys(*a.DisplayName)...)
	}
	for _, k := range nameKeys {
		if slices.Contains(keys, k) {
			return true
		}
	}
	return false
}

// matchHeldAsset finds the single asset this account currently holds that a
// statement row or holding names, preferring an exact ticker over the printed
// company name. Ambiguous names return nil and leave the ordinary resolution
// path to ask for more detail.
func matchHeldAsset(held []model.Asset, symbol, name, kind string) *model.Asset {
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	nameKeys := assetNameKeys(name)
	var exact, named []model.Asset
	for _, a := range held {
		if kind != "" && a.Kind != kind {
			continue
		}
		if sym != "" && strings.EqualFold(a.Symbol, sym) {
			exact = append(exact, a)
			continue
		}
		if assetMatchesName(a, nameKeys) {
			named = append(named, a)
		}
	}
	if len(exact) == 1 {
		return &exact[0]
	}
	if len(exact) == 0 && len(named) == 1 {
		return &named[0]
	}
	return nil
}

// accountHeldAssets lists the non-cash assets currently held in the account.
func (s *TransactionService) accountHeldAssets(ctx context.Context, account *model.Account) ([]model.Asset, error) {
	if s.db == nil {
		return nil, nil
	}
	var held []model.Asset
	err := s.db.WithContext(ctx).Model(&model.Asset{}).
		Where("assets.id IN (SELECT asset_id FROM positions WHERE user_id = ? AND account_id = ? AND quantity <> 0 AND deleted_at IS NULL)", account.UserID, account.ID).
		Where("assets.kind <> ?", model.AssetKindFiat).
		Order("assets.symbol, assets.id").Find(&held).Error
	return held, err
}

// resolveStatementAssets resolves every security named by a statement against
// the account's current holdings, then against existing global assets, before
// rows and holdings are previewed. Rows and positions with the same printed
// symbol share one decision. A symbol that matches nothing in the account is
// reported in previews so the owner can confirm or edit it before commit.
func (s *TransactionService) resolveStatementAssets(
	ctx context.Context,
	account *model.Account,
	rows []ingestion.ParsedRow,
	positions []ingestion.ParsedPosition,
	symbols map[string]string,
) ([]ingestion.ParsedRow, []ingestion.ParsedPosition, []ImportAssetPreview, []AccountAssetChoice, error) {
	outRows := slices.Clone(rows)
	outPos := slices.Clone(positions)
	held, err := s.accountHeldAssets(ctx, account)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	choices := make([]AccountAssetChoice, 0, len(held))
	for _, a := range held {
		c := AccountAssetChoice{Symbol: a.Symbol}
		if a.DisplayName != nil {
			c.Name = strings.TrimSpace(*a.DisplayName)
		}
		choices = append(choices, c)
	}
	type keyInfo struct{ orig, kind, name string }
	var keys []keyInfo
	index := map[string]int{}
	addKey := func(sym, kind, name string) {
		orig := strings.TrimSpace(sym)
		if orig == "" {
			return
		}
		id := strings.ToUpper(orig)
		if i, ok := index[id]; ok {
			if keys[i].kind == "" && strings.TrimSpace(kind) != "" {
				keys[i].kind = strings.ToLower(strings.TrimSpace(kind))
			}
			if keys[i].name == "" && strings.TrimSpace(name) != "" {
				keys[i].name = strings.TrimSpace(name)
			}
			return
		}
		index[id] = len(keys)
		keys = append(keys, keyInfo{orig: orig, kind: strings.ToLower(strings.TrimSpace(kind)), name: strings.TrimSpace(name)})
	}
	for _, r := range rows {
		addKey(r.Symbol, r.AssetKind, r.AssetName)
	}
	for _, p := range positions {
		addKey(p.Symbol, p.AssetKind, p.Name)
	}
	type decision struct {
		symbol, kind string
		rewrite      bool
	}
	decisions := map[string]decision{}
	var previews []ImportAssetPreview
	for _, k := range keys {
		kind := k.kind
		chosen := k.orig
		if v := strings.TrimSpace(symbols[k.orig]); v != "" {
			chosen = v
		} else if v := strings.TrimSpace(symbols[strings.ToUpper(k.orig)]); v != "" {
			chosen = v
		}
		chosen = strings.ToUpper(strings.TrimSpace(chosen))
		if chosen == "" {
			chosen = strings.ToUpper(k.orig)
		}
		asset := matchHeldAsset(held, chosen, k.name, kind)
		matchedAccount := asset != nil
		ambiguous := false
		if asset == nil && kind != "" {
			global, gerr := s.resolveAsset(ctx, chosen, kind)
			if errors.Is(gerr, errAmbiguousAsset) {
				ambiguous = true
			} else if gerr != nil {
				return nil, nil, nil, nil, gerr
			} else if global != nil {
				asset = global
			}
		}
		id := strings.ToUpper(k.orig)
		if asset == nil && (kind == "" || ambiguous) {
			// A bare symbol or an ambiguous one keeps the existing detailed
			// resolver error path; nothing is rewritten or guessed here.
			continue
		}
		targetSymbol, targetKind := chosen, kind
		status := AssetNew
		if asset != nil {
			targetSymbol, targetKind = asset.Symbol, asset.Kind
			status = AssetExisting
		}
		decisions[id] = decision{symbol: targetSymbol, kind: targetKind, rewrite: true}
		if kind != "" {
			previews = append(previews, ImportAssetPreview{
				Source: k.orig, Symbol: targetSymbol, Name: k.name,
				AssetStatus: status, InAccount: matchedAccount,
				NeedsConfirmation: !matchedAccount,
			})
		}
	}
	for i := range outRows {
		id := strings.ToUpper(strings.TrimSpace(outRows[i].Symbol))
		if d, ok := decisions[id]; ok && d.rewrite {
			outRows[i].Symbol = d.symbol
			outRows[i].AssetKind = d.kind
			if outRows[i].AssetName == "" {
				outRows[i].AssetName = keys[index[id]].name
			}
		}
	}
	for i := range outPos {
		id := strings.ToUpper(strings.TrimSpace(outPos[i].Symbol))
		if d, ok := decisions[id]; ok && d.rewrite {
			outPos[i].Symbol = d.symbol
			outPos[i].AssetKind = d.kind
			if outPos[i].Name == "" {
				outPos[i].Name = keys[index[id]].name
			}
		}
	}
	return outRows, outPos, previews, choices, nil
}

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
