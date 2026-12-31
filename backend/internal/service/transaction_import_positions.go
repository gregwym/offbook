package service

import (
	"cmp"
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
	// UnvestedQuantity is the statement's outstanding share units for this
	// holding, shown separately and never added to the holding quantity.
	UnvestedQuantity *decimal.Decimal `json:"unvested_quantity,omitempty"`
	// UnvestedExplained is true when the account total exceeds the statement's
	// holdings by exactly the outstanding units: the gap is unvested units,
	// not an unexplained difference.
	UnvestedExplained bool `json:"unvested_explained,omitempty"`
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

// ImportAssetPreview is one security named by a stock plan statement and the
// asset its rows and holdings are booked to.
type ImportAssetPreview struct {
	Source      string      `json:"source"`
	Symbol      string      `json:"symbol"`
	Name        string      `json:"name,omitempty"`
	AssetStatus AssetStatus `json:"asset_status,omitempty"`
	InAccount   bool        `json:"in_account,omitempty"`
	// NeedsConfirmation: the statement prints no ticker and no single holding of
	// the account is this security. The import waits for the owner's ticker, so
	// that a later sync of the holding finds the same asset.
	NeedsConfirmation bool `json:"needs_confirmation,omitempty"`
	// Settled: this statement repeats entries that an earlier import booked, so
	// it stays with their asset. Undoing that import frees the choice.
	Settled bool `json:"settled,omitempty"`
}

// ErrAssetUnconfirmed refuses an import that would book a security under a
// symbol made up from its name.
var ErrAssetUnconfirmed = errors.New("enter the ticker of each security that the statement names without one")

// AssetTypePreview is a symbol whose asset kind the file and existing assets do
// not settle. Kind is the type confirmed in the preview, empty while the owner
// still has to choose one.
type AssetTypePreview struct {
	Symbol string `json:"symbol"`
	Name   string `json:"name,omitempty"`
	Kind   string `json:"kind,omitempty"`
	FromAI bool   `json:"from_ai,omitempty"`
}

// ErrAssetKindRequired refuses a commit that would drop trades whose symbol
// still has no asset kind. The preview asks for each kind once per symbol.
var ErrAssetKindRequired = errors.New("choose an asset type for each new symbol before importing")

// assetKindChoice reads the owner's confirmed asset type for a symbol.
func assetKindChoice(choices map[string]string, symbol string) string {
	valid := func(value string) string {
		kind := strings.ToLower(strings.TrimSpace(value))
		if slices.Contains(positionAssetKinds, kind) {
			return kind
		}
		return ""
	}
	for key, value := range choices {
		if strings.EqualFold(strings.TrimSpace(key), strings.TrimSpace(symbol)) {
			return valid(value)
		}
	}
	return ""
}

// AccountAssetChoice is a holding in the destination account offered when an
// extracted symbol does not match one by itself.
type AccountAssetChoice struct {
	Symbol string `json:"symbol"`
	Name   string `json:"name,omitempty"`
}

// matchHeldAssets lists the holdings that a security printed by name can be:
// those of that name, or else those whose name starts with all of its words. A
// statement often prints a short name where the bank has the full one.
func matchHeldAssets(held []model.Asset, symbol, name string) []model.Asset {
	key, words := ingestion.AssetNameKey(name), ingestion.NameWords(name)
	var out, longer []model.Asset
	for _, a := range held {
		if a.Kind == model.AssetKindCrypto {
			continue
		}
		display := value(a.DisplayName)
		sameName := key != "" && !strings.EqualFold(display, a.Symbol) && ingestion.AssetNameKey(display) == key
		// One word in capitals can be the ticker itself.
		if a.Symbol == symbol && name == symbol || sameName {
			out = append(out, a)
		} else if full := ingestion.NameWords(display); len(words) > 0 && !strings.EqualFold(display, a.Symbol) &&
			len(full) > len(words) && slices.Equal(full[:len(words)], words) {
			longer = append(longer, a)
		}
	}
	if len(out) == 0 {
		return longer
	}
	return out
}

// accountHeldAssets lists the non-cash assets currently held in the account.
func (s *TransactionService) accountHeldAssets(ctx context.Context, account *model.Account) ([]model.Asset, error) {
	var held []model.Asset
	err := s.db.WithContext(ctx).
		Where("id IN (SELECT asset_id FROM positions WHERE user_id = ? AND account_id = ? AND quantity <> 0 AND deleted_at IS NULL)", account.UserID, account.ID).
		Where("kind <> ?", model.AssetKindFiat).
		Order("symbol, id").Find(&held).Error
	return held, err
}

// bookedAsset is the asset that an earlier import booked this line to: the same
// line of the same file, or an entry of that day and amount that names the same
// security. It is 0 when no import that still counts has the line.
func (b accountBook) bookedAsset(source, key, name string, row ingestion.ParsedRow) int64 {
	if e := b.link(source, key); e != nil {
		return e.AssetID
	}
	if row.Report() {
		return 0
	}
	for _, e := range b.Links {
		// A dividend names the security too, but it is cash and has no symbol.
		if e.Source != source || e.TransactionID == nil || e.Original.Symbol == "" || e.BookedDate != row.Date.Format(time.DateOnly) || !e.Amount.Equal(row.Amount) ||
			!strings.Contains(strings.ToUpper(e.Original.Security+" "+e.Original.Description), strings.ToUpper(name)) {
			continue
		}
		if t := b.row(*e.TransactionID); t != nil {
			return t.AssetID
		}
	}
	return 0
}

// statementSecurities are the securities that rows name without a ticker.
func statementSecurities(ext *ingestion.Extraction) []ingestion.ParsedPosition {
	var out []ingestion.ParsedPosition
	for _, r := range ext.Lines() {
		if r.Security != "" && !slices.ContainsFunc(out, func(p ingestion.ParsedPosition) bool { return p.Symbol == r.Symbol }) {
			out = append(out, ingestion.ParsedPosition{Symbol: r.Symbol, Name: r.Security, AssetKind: cmp.Or(r.AssetKind, model.AssetKindEquity)})
		}
	}
	return out
}

// namesSecurities reports whether a statement leaves out the ticker of a
// security, so the account decides which asset it is.
func namesSecurities(ext *ingestion.Extraction) bool {
	return slices.ContainsFunc(ext.Lines(), func(r ingestion.ParsedRow) bool { return r.Security != "" }) ||
		slices.ContainsFunc(ext.Positions, func(p ingestion.ParsedPosition) bool { return p.Security != "" })
}

// resolveStatementAssets gives every security that a statement prints only by
// name one asset, for its new rows and its holding alike. In order: what the
// entries that this statement repeats are booked to, the owner's choice, the
// one holding it matches. Without any of these the import waits for the owner
// to give the ticker. A repeated row always stays with its own entry.
func (s *TransactionService) resolveStatementAssets(ctx context.Context, account *model.Account, ext *ingestion.Extraction, b accountBook) (*ingestion.Extraction, []ImportAssetPreview, []AccountAssetChoice, error) {
	held, err := s.accountHeldAssets(ctx, account)
	if err != nil {
		return nil, nil, nil, err
	}
	var previews []ImportAssetPreview
	type target struct{ symbol, kind string }
	targets := map[string]target{}
	out := *ext
	out.Rows, out.Positions = slices.Clone(ext.Rows), slices.Clone(ext.Positions)
	for _, p := range statementSecurities(ext) {
		if _, done := targets[p.Symbol]; done || !p.Valid() {
			continue
		}
		view := ImportAssetPreview{Source: p.Symbol, Symbol: p.Symbol, Name: p.Name, AssetStatus: AssetNew}
		var asset *model.Asset
		var latest time.Time
		repeated := map[int]bool{}
		for i, row := range ext.Rows {
			if row.Symbol != p.Symbol || !row.Valid() {
				continue
			}
			id := b.bookedAsset(ext.Source, checksum(s.documentHash, row.Line), p.Name, row)
			if id == 0 {
				continue
			}
			booked, err := s.assetRepo.GetByID(ctx, id)
			if err != nil {
				return nil, nil, nil, err
			}
			out.Rows[i].Symbol, out.Rows[i].AssetKind = booked.Symbol, booked.Kind
			repeated[i] = true
			if asset == nil || !row.Date.Before(latest) {
				asset, latest = booked, row.Date
			}
		}
		view.Settled = asset != nil
		if asset == nil {
			chosen := strings.ToUpper(strings.TrimSpace(s.review.Symbols[p.Symbol]))
			var matches []model.Asset
			if chosen == "" {
				matches = matchHeldAssets(held, p.Symbol, p.Name)
			} else {
				p.Symbol = chosen
				for _, a := range held {
					if a.Symbol == chosen {
						matches = append(matches, a)
					}
				}
			}
			if len(matches) == 1 {
				asset = &matches[0]
			} else {
				view.NeedsConfirmation = chosen == ""
				// A name is no ticker to look up or to suggest.
				if chosen != "" || p.Name == p.Symbol {
					if asset, err = s.resolveAsset(ctx, p.Symbol, p.AssetKind); err != nil {
						return nil, nil, nil, err
					}
				}
			}
		}
		t := target{p.Symbol, p.AssetKind}
		if asset != nil {
			t = target{asset.Symbol, asset.Kind}
			view.AssetStatus = AssetExisting
			view.InAccount = slices.ContainsFunc(held, func(a model.Asset) bool { return a.ID == asset.ID })
		}
		view.Symbol = t.symbol
		if view.NeedsConfirmation && p.Name != view.Source {
			view.Symbol = ""
		}
		targets[view.Source] = t
		previews = append(previews, view)
		for i, row := range ext.Rows {
			if row.Symbol == view.Source && !repeated[i] {
				out.Rows[i].Symbol, out.Rows[i].AssetKind = t.symbol, t.kind
			}
		}
	}
	out.Repeats = slices.Clone(ext.Repeats)
	for i := range out.Repeats {
		r := &out.Repeats[i]
		if _, ok := targets[r.Symbol]; ok {
			stays := slices.IndexFunc(out.Rows, func(o ingestion.ParsedRow) bool { return o.Line == r.Of })
			r.Symbol, r.AssetKind = out.Rows[stays].Symbol, out.Rows[stays].AssetKind
		}
	}
	for i := range out.Positions {
		p := &out.Positions[i]
		if p.Security == "" {
			continue
		}
		t, ok := targets[p.Symbol]
		if matches := matchHeldAssets(held, p.Symbol, p.Security); !ok && len(matches) == 1 {
			t, ok = target{matches[0].Symbol, matches[0].Kind}, true
			targets[p.Symbol] = t
		}
		if ok {
			p.Symbol, p.AssetKind, p.Security = t.symbol, t.kind, ""
		}
	}
	out.Vesting = slices.Clone(ext.Vesting)
	for i := range out.Vesting {
		if t, ok := targets[out.Vesting[i].Symbol]; ok {
			out.Vesting[i].Symbol = t.symbol
		}
	}
	choices := make([]AccountAssetChoice, 0, len(held))
	for _, a := range held {
		choices = append(choices, AccountAssetChoice{Symbol: a.Symbol, Name: value(a.DisplayName)})
	}
	return &out, previews, choices, nil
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
	if p.Security != "" {
		pv.Error = fmt.Sprintf("The statement prints no ticker for %s, and no holding of this account has that name", p.Security)
	}
	if pv.Error != "" {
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
	unvestedBySymbol := map[string]decimal.Decimal{}
	for _, v := range ext.Vesting {
		unvestedBySymbol[v.Symbol] = v.UnvestedQuantity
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
			for _, v := range res.Changes {
				if v.AssetID == assetID && v.Blocked == "" {
					fold = fold.Add(v.through(p.AsOf))
				}
			}
			eff := statementEffect(fold, p.Quantity)
			pv.Effect = &eff
			if unvested, ok := unvestedBySymbol[p.Symbol]; ok {
				unvested := unvested
				pv.UnvestedQuantity = &unvested
				if unvested.IsPositive() && fold.Sub(p.Quantity).Equal(unvested) {
					pv.UnvestedExplained = true
				}
				if !pv.UnvestedExplained && unvested.IsPositive() && assetID != 0 && s.db != nil {
					var held decimal.Decimal
					if qerr := s.db.WithContext(ctx).Model(&model.Position{}).
						Where("user_id = ? AND account_id = ? AND asset_id = ? AND deleted_at IS NULL", userID, account.ID, assetID).
						Pluck("quantity", &held).Error; qerr == nil && held.Sub(p.Quantity).Equal(unvested) {
						pv.UnvestedExplained = true
					}
				}
			}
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
	bySymbol := map[string]int64{}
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
		bySymbol[p.Symbol] = asset.ID
		targets = append(targets, target{asset.ID, p.Quantity, p.AsOf})
	}
	currency := ""
	if ext.Statement != nil {
		currency = ext.Statement.Currency
	}
	for _, v := range ext.Vesting {
		assetID, ok := bySymbol[v.Symbol]
		if !ok {
			continue
		}
		vested, unvested := v.VestedQuantity, v.UnvestedQuantity
		total, zero := vested.Add(unvested), decimal.Zero
		row := &model.HoldingVestingEvidence{
			UserID: userID, AccountID: account.ID, AssetID: assetID, AsOf: v.AsOf.UTC(),
			Source: model.VestingSourceStatement, Quantity: &total, VestedQuantity: &vested,
			UnvestedQuantity: &unvested, UnknownQuantity: &zero, Currency: currency,
			State: model.VestingComplete,
		}
		if err := repository.RecordHoldingVestingEvidence(ctx, s.db, row); err != nil {
			return fmt.Errorf("record statement vesting for %s: %w", v.Symbol, err)
		}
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
	obs := repository.NewBalanceObservationRepository(s.db)
	if ds, ok := printedDepositOpening(ext, account.AccountType); ok {
		for _, r := range []struct {
			kind string
			day  time.Time
			qty  decimal.Decimal
		}{{"opening", ds.Start, ds.Opening}, {"closing", ds.End, ds.Closing}} {
			if r.kind == "closing" && slices.ContainsFunc(targets, func(t target) bool {
				return t.assetID == closing && t.quantity.Equal(r.qty) && dayOf(t.asOf) == dayOf(r.day)
			}) {
				continue
			}
			var count int64
			if err := s.db.WithContext(ctx).Model(&model.AccountBalanceObservation{}).
				Where("user_id = ? AND account_id = ? AND asset_id = ? AND source = 'statement' AND report_kind = ? AND (as_of AT TIME ZONE 'UTC')::date = ? AND observed_quantity = ?",
					userID, account.ID, closing, r.kind, r.day.Format(time.DateOnly), r.qty).
				Count(&count).Error; err != nil {
				return fmt.Errorf("check printed statement balance: %w", err)
			}
			if count > 0 {
				continue
			}
			if err := obs.Insert(ctx, &model.AccountBalanceObservation{UserID: userID, AccountID: account.ID, AssetID: closing, AsOf: r.day, Source: "statement", ReportKind: r.kind, ObservedQuantity: r.qty, ImportJobID: jobID}); err != nil {
				return err
			}
			if err := s.refreshPosition(ctx, userID, account.ID, closing); err != nil {
				return err
			}
			res.PositionsReconciled++
		}
	}
	if len(targets) == 0 {
		return nil
	}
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
