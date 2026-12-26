package plaid

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"golang.org/x/text/currency"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// HoldingsReconcileResult summarizes a /investments/holdings/get
// reconciliation. PositionsAdjusted counts first openings established by the snapshot.
type HoldingsReconcileResult struct {
	Holdings          int `json:"holdings"`
	PositionsAdjusted int `json:"positions_adjusted"`
	PricesObserved    int `json:"prices_observed"`
	complete          map[string]completePortfolio
	assetBySecurity   map[investmentSecurityKey]int64
	deferred          *holdingsImport
	reports           []reportedHolding
}

type reportedHolding struct {
	key      observedPositionKey
	quantity decimal.Decimal
	cost     *decimal.Decimal
	// foreignCost marks a cost in another currency than positions keep.
	foreignCost bool
	asOf        time.Time
}

func (r *HoldingsReconcileResult) recordReports(ctx context.Context, tx *gorm.DB, userID int64) error {
	rows := repository.NewTransactionRepository(tx)
	obs := repository.NewBalanceObservationRepository(tx)
	positions := repository.NewPositionRepository(tx)
	for _, portfolio := range r.complete {
		for _, key := range portfolio.closed {
			if err := obs.Insert(ctx, &model.AccountBalanceObservation{
				UserID: userID, AccountID: key.accountID, AssetID: key.assetID,
				ObservedQuantity: decimal.Zero, AsOf: portfolio.asOf, Source: "plaid",
			}); err != nil {
				return err
			}
		}
	}
	for _, p := range r.reports {
		key := p.key
		rec, err := service.ReconcilePosition(ctx, rows, obs, userID, key.accountID, key.assetID, p.quantity, p.asOf, "plaid", reportLocalDay(p.asOf))
		if err != nil {
			return fmt.Errorf("plaid: reconcile holding: %w", err)
		}
		if rec != nil {
			r.PositionsAdjusted++
		}
		qty, err := rows.FoldQuantity(ctx, userID, key.accountID, key.assetID)
		if err != nil {
			return err
		}
		position := &model.Position{UserID: userID, AccountID: key.accountID, AssetID: key.assetID, Quantity: qty}
		// The reported cost is that of the reported units, not of the ledger's.
		sameUnits := qty.Equal(p.quantity)
		if sameUnits {
			position.CostBasis = p.cost
		}
		if err := positions.Upsert(ctx, position); err != nil {
			return err
		}
		if p.foreignCost || !sameUnits {
			if err := tx.WithContext(ctx).Model(&model.Position{}).Where("account_id = ? AND asset_id = ?", key.accountID, key.assetID).Update("cost_basis", nil).Error; err != nil {
				return fmt.Errorf("plaid: clear cost: %w", err)
			}
			// The entries may still say what every unit cost.
			if _, err := service.RefreshTraded(ctx, tx, userID, key.accountID, key.assetID); err != nil {
				return err
			}
		}
	}
	return nil
}

// A DATE without an activity start follows the server's local calendar day
// of the report instant. The observation keeps its original UTC timestamp.
func reportLocalDay(at time.Time) time.Time {
	year, month, day := at.In(time.Local).Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

type completePortfolio struct {
	asOf            time.Time
	currency        string
	held            map[int64]bool
	closed          []observedPositionKey
	hasCashOrMargin bool
}

func (p completePortfolio) covers(currency string, cashID int64) bool {
	return p.currency == currency && (!p.hasCashOrMargin || p.held[cashID])
}

func (s *Service) syncHoldings(ctx context.Context, userID int64, plaidItemID string, portfoliosNeedingHoldings []string, withHistory, recordStatus bool) (result HoldingsReconcileResult, retErr error) {
	if !s.Configured() || s.acctRepo == nil || s.assetRepo == nil || s.positionRepo == nil || s.db == nil {
		return HoldingsReconcileResult{}, ErrNotConfigured
	}
	item, err := findItem(ctx, s.itemRepo, userID, plaidItemID)
	if err != nil {
		return HoldingsReconcileResult{}, err
	}
	statusCtx := context.WithoutCancel(ctx)
	if recordStatus {
		if err := s.itemRepo.UpdateSyncStatus(statusCtx, userID, item.ID, "syncing", nil); err != nil {
			return HoldingsReconcileResult{}, fmt.Errorf("plaid: mark holdings syncing: %w", err)
		}
	}
	defer func() {
		// A login requirement takes priority even if another product failed.
		if retErr != nil && (recordStatus || isReauthRequired(retErr) || item.LastSyncStatus == "ok_with_errors") {
			s.recordSyncFailure(statusCtx, item, retErr)
		}
	}()
	token, err := s.accessToken(item)
	if err != nil {
		return HoldingsReconcileResult{}, err
	}

	started := s.nowUTC()
	snapshot, err := s.client.FetchHoldings(ctx, token)
	if err != nil {
		return HoldingsReconcileResult{}, err
	}

	plan := holdingsImport{snapshot, portfoliosNeedingHoldings, started, recordStatus}
	if withHistory {
		// Resolve asset IDs in the history transaction. Record the quantities
		// only after its trades, so the initial opening excludes those flows.
		result.deferred = &plan
		return result, nil
	}
	return s.saveHoldings(ctx, item, plan)
}

func (s *Service) saveHoldings(ctx context.Context, item *model.PlaidItem, plan holdingsImport) (HoldingsReconcileResult, error) {
	userID := item.UserID
	var result HoldingsReconcileResult
	var reconcileErr error
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(ctx, tx, userID); err != nil {
			return err
		}
		itemRepo := repository.NewPlaidItemRepository(tx)
		if _, err := itemRepo.GetByID(ctx, userID, item.ID); err != nil {
			return err
		}
		connection, err := loadItemAccounts(tx, item)
		if err != nil {
			return err
		}
		result, reconcileErr = plan.apply(ctx, tx, item, connection)
		if reconcileErr == nil || errors.Is(reconcileErr, errInvestmentAssetConflict) {
			if err := result.recordReports(ctx, tx, userID); err != nil {
				return err
			}
		}
		if errors.Is(reconcileErr, errInvestmentAssetConflict) {
			return nil
		}
		return reconcileErr
	})
	if err != nil {
		return HoldingsReconcileResult{}, err
	}
	return result, reconcileErr
}

type holdingsImport struct {
	snapshot     HoldingsResult
	required     []string
	asOf         time.Time
	recordStatus bool
}

func knownStockPlanConnection(item *model.PlaidItem) bool {
	if item == nil {
		return false
	}
	for _, value := range []*string{item.InstitutionName, item.InstitutionID} {
		if value != nil && strings.Contains(strings.ToLower(*value), "shareworks") {
			return true
		}
	}
	return false
}

func knownStockPlanAccount(item *model.PlaidItem, ref accountRef) bool {
	return knownStockPlanConnection(item) || strings.Contains(strings.ToLower(ref.InstitutionSlug), "shareworks")
}

func (h holdingsImport) apply(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, connection itemAccounts) (HoldingsReconcileResult, error) {
	snapshot, userID, asOf := h.snapshot, item.UserID, h.asOf
	result := HoldingsReconcileResult{Holdings: len(snapshot.Holdings)}
	// Positions keep their cost in the owner's primary currency (ADR-0013 §4).
	var primary string
	if err := tx.WithContext(ctx).Model(&model.Asset{}).
		Where("id = (SELECT primary_currency_asset_id FROM users WHERE id = ?)", userID).
		Pluck("symbol", &primary).Error; err != nil {
		return result, fmt.Errorf("plaid: load primary currency: %w", err)
	}
	accountIDCache := map[string]accountRef{}
	assetBySecurity := make(map[investmentSecurityKey]int64, len(snapshot.Holdings))
	cashAliases := make(map[string]int64)
	var assetConflict bool

	// Resolve the accounts first so stock plan identity is known before rows
	// are grouped; the same connection may also hold an ordinary brokerage.
	for _, h := range snapshot.Holdings {
		if _, ok := accountIDCache[h.PlaidAccountID]; !ok {
			if ref, err := resolveAccount(ctx, tx, item, h.PlaidAccountID, accountIDCache); err == nil && ref.ID != 0 {
				accountIDCache[h.PlaidAccountID] = ref
			}
		}
	}
	for id := range snapshot.PortfolioBalances {
		if _, ok := accountIDCache[id]; !ok {
			if ref, err := resolveAccount(ctx, tx, item, id, accountIDCache); err == nil && ref.ID != 0 {
				accountIDCache[id] = ref
			}
		}
	}
	for i := range snapshot.Holdings {
		h := &snapshot.Holdings[i]
		if snapshot.StockPlanAccounts[h.PlaidAccountID] || knownStockPlanAccount(item, accountIDCache[h.PlaidAccountID]) {
			h.StockPlanAccount = true
		}
	}
	groups := groupHoldings(snapshot.Holdings, primary)
	snapshot.Holdings = uniqueReportedHoldings(snapshot.Holdings)
	// The holdings response is newer than account discovery. An explicitly
	// zero total can confirm an empty snapshot; an omitted account cannot.
	missing := make(map[string]bool)
	for _, id := range h.required {
		missing[id] = true
	}
	for id, balance := range snapshot.PortfolioBalances {
		if balance.confirmedEmpty() {
			delete(missing, id)
		} else {
			missing[id] = true
		}
	}

	securities := make(map[string]PlaidSecurity, len(snapshot.Securities))
	for _, sec := range snapshot.Securities {
		if SecuritySymbol(sec) != "" {
			securities[sec.PlaidSecurityID] = sec
		}
	}

	for _, h := range h.snapshot.Holdings {
		// A missing quantity is a partial response. Keep its trades and other
		// reports, but do not count the account as missing.
		if _, known := securities[h.PlaidSecurityID]; known && (h.MissingQuantity || !h.Quantity.IsZero()) {
			delete(missing, h.PlaidAccountID)
		}
	}
	for id := range missing {
		if connection.open(id) {
			return result, errors.New("investment holdings missing for a reported balance; retry sync in Linked Institutions")
		}
	}
	priceRepo := repository.NewPriceRepository(tx)

	assets := repository.NewAssetRepository(tx)

	type reportedPrice struct {
		currency string
		amount   decimal.Decimal
		asOf     time.Time
	}
	type reportedPosition struct {
		plaidAccountID      string
		quantity            decimal.Decimal
		costBasis           decimal.Decimal
		prices              []reportedPrice
		unconfirmed         bool
		symbol, reason      string
		needsPortfolioTotal bool
		incompleteCostBasis bool
		foreignCostBasis    bool
		split               bool
	}
	type skippedHolding struct {
		key            observedPositionKey
		symbol, reason string
	}
	var skipped []skippedHolding
	skip := func(key observedPositionKey, position reportedPosition) {
		if position.reason == "" {
			position.reason = "Portfolio total could not confirm this quantity"
		}
		skipped = append(skipped, skippedHolding{key, position.symbol, position.reason})
	}
	identities := make(map[observedPositionKey][]investmentSecurityKey)
	positions := make(map[observedPositionKey]reportedPosition)
	for _, h := range snapshot.Holdings {
		if !connection.open(h.PlaidAccountID) {
			continue
		}
		ref, err := resolveAccount(ctx, tx, item, h.PlaidAccountID, accountIDCache)
		if err != nil {
			// No local account — caller should have run sync-accounts.
			return result, fmt.Errorf("plaid: holdings: %w", err)
		}
		security, ok := securities[h.PlaidSecurityID]
		if !ok {
			continue
		}
		securityKey := investmentSecurityKey{h.PlaidAccountID, h.PlaidSecurityID}
		group := groups[securityKey]
		duplicate := len(group.rows) > 1
		conflicting := duplicate && group.conflict
		reason := ""
		switch {
		case group.quantitiesDiffer:
			reason = "Plaid reported different quantities for the same security"
		case conflicting:
			reason = "Plaid returned conflicting details for the same security"
		case h.MissingQuantity:
			reason = "Plaid did not report a quantity"
		}
		assetID, err := resolveHoldingCash(ctx, tx, assets, userID, ref, security)
		if err != nil {
			return result, err
		}
		if assetID == 0 {
			assetID, err = resolveInvestmentAsset(ctx, tx, assets, userID, ref, security)
		} else if assetID != ref.AssetID {
			// Count cash once in the portfolio, but keep the observation
			// on the old balance without opening a second one.
			if conflicting || h.MissingQuantity {
				skip(observedPositionKey{ref.ID, assetID}, reportedPosition{symbol: SecuritySymbol(security), reason: reason})
			} else {
				assetBySecurity[securityKey] = ref.AssetID
				cashAliases[h.PlaidAccountID] = assetID
				if err := repository.NewBalanceObservationRepository(tx).Insert(ctx, &model.AccountBalanceObservation{
					UserID: userID, AccountID: ref.ID, AssetID: assetID,
					ObservedQuantity: h.Quantity, AsOf: asOf, Source: "plaid",
				}); err != nil {
					return result, err
				}
			}
			continue
		}
		if errors.Is(err, errInvestmentAssetConflict) {
			assetConflict = true
			assetBySecurity[securityKey] = 0
			continue
		}
		if err != nil {
			return result, err
		}
		assetBySecurity[securityKey] = assetID

		// A snapshot can contain several holdings for the same ledger asset.
		key := observedPositionKey{ref.ID, assetID}
		position, anotherSecurity := positions[key]
		if SecurityKind(security.Type, security.IsCashEquivalent) != model.AssetKindFiat {
			identities[key] = append(identities[key], securityKey)
		}
		position.plaidAccountID = h.PlaidAccountID
		if conflicting && group.quantity != nil && SecurityKind(security.Type, security.IsCashEquivalent) != model.AssetKindFiat {
			// Split quantities inform the current view, never a historical opening.
			position.split = true
			h.Quantity = *group.quantity
			h.InstitutionPrice = group.price
		}
		position.quantity = position.quantity.Add(h.Quantity)
		position.unconfirmed = position.unconfirmed || conflicting || h.MissingQuantity
		position.symbol = SecuritySymbol(security)
		if reason != "" {
			position.reason = reason
		}
		position.needsPortfolioTotal = position.needsPortfolioTotal || anotherSecurity || duplicate
		position.costBasis = position.costBasis.Add(h.CostBasis)
		position.incompleteCostBasis = position.incompleteCostBasis || h.MissingCost
		position.foreignCostBasis = position.foreignCostBasis || (!h.CostBasis.IsZero() && h.IsoCurrencyCode != primary)
		if !h.InstitutionPrice.IsZero() {
			currency := security.IsoCurrencyCode
			if currency == "" {
				currency = "USD"
			}
			position.prices = append(position.prices, reportedPrice{currency, h.InstitutionPrice, priceTime(h.PriceDate, asOf)})
		}
		positions[key] = position
	}
	complete := completePortfolios(snapshot, assetBySecurity, asOf)
	for key, group := range groups {
		if group.conflict {
			delete(complete, key.accountID)
		}
	}
	for key, keys := range identities {
		if len(keys) < 2 {
			continue
		}
		first := keys[0]
		ambiguous := false
		for _, other := range keys[1:] {
			if !sameInstrument(securities[first.securityID], securities[other.securityID]) {
				ambiguous = true
				break
			}
		}
		if ambiguous {
			delete(complete, first.accountID)
			position := positions[key]
			position.unconfirmed, position.split, position.reason = true, false, "Different securities share a ticker. Review the matches in Holdings"
			positions[key] = position
		}
	}
	for _, keys := range identities {
		if len(keys) < 2 {
			continue
		}
		_, confirmed := complete[keys[0].accountID]
		for _, k := range keys {
			groups[k].ambiguous = !confirmed
		}
	}
	if err := storeHoldingLinks(ctx, tx, item, accountIDCache, snapshot, groups, securities, assetBySecurity, asOf); err != nil {
		return result, err
	}
	// Neither cash identity is absent. Other securities still reconcile.
	for id, alias := range cashAliases {
		if portfolio, ok := complete[id]; ok {
			portfolio.held[alias] = true
		}
	}
	// An explicitly empty portfolio still needs a current ledger projection.
	// A bank sync can succeed or fail independently on the same connection.
	for id, portfolio := range complete {
		if len(portfolio.held) != 0 || !connection.open(id) ||
			(h.required != nil && !slices.Contains(h.required, id)) {
			continue
		}
		if err := projectEmptyPortfolio(ctx, tx, item, id, portfolio.currency); err != nil {
			return result, err
		}
	}
	previous, err := priorHoldings(ctx, tx, item)
	if err != nil {
		return result, err
	}
	for _, prior := range previous {
		// Cash and other assets can date a notice but never imply a closure.
		if !prior.CheckAbsence {
			continue
		}
		id := prior.PlaidAccountID
		if !connection.open(id) {
			continue
		}
		if h.required != nil && !slices.Contains(h.required, id) {
			continue
		}
		key := observedPositionKey{prior.AccountID, prior.AssetID}
		portfolio, ok := complete[id]
		position, present := positions[key]
		if present && !position.quantity.IsZero() {
			continue
		}
		// A zero row and an omitted security need the same proof. Neither
		// may go through the individual holding path below.
		delete(positions, key)
		if !present && prior.Closed {
			continue
		}
		if !ok || !portfolio.covers(prior.Currency, prior.PrimaryQuoteAssetID) {
			position.symbol = prior.Symbol
			skip(key, position)
			continue
		}
		if !prior.AsOf.After(asOf) {
			portfolio.closed = append(portfolio.closed, key)
			complete[id] = portfolio
		}
	}
	type quoteKey struct {
		assetID  int64
		currency string
		asOf     time.Time
	}
	prices := make(map[quoteKey]decimal.Decimal)
	for key, reported := range positions {
		portfolio, confirmed := complete[reported.plaidAccountID]
		if !reported.split {
			if reported.unconfirmed || (reported.needsPortfolioTotal && !confirmed) {
				skip(key, reported)
				continue
			}
			// A first zero can anchor an opening just as a positive report can.
			// Require the same coverage as a closure, except for explicit cash.
			ref := accountIDCache[reported.plaidAccountID]
			if reported.quantity.IsZero() && key.assetID != ref.AssetID {
				quote, err := assets.GetByID(ctx, ref.AssetID)
				if err != nil {
					return result, err
				}
				if !confirmed || !portfolio.covers(quote.Symbol, ref.AssetID) {
					skip(key, reported)
					continue
				}
			}
			p := reportedHolding{key: key, quantity: reported.quantity, foreignCost: reported.foreignCostBasis, asOf: asOf}
			if !reported.incompleteCostBasis && !reported.foreignCostBasis {
				p.cost = &reported.costBasis
			}
			result.reports = append(result.reports, p)
		}
		for _, quote := range reported.prices {
			market := quoteKey{key.assetID, quote.currency, quote.asOf}
			if previous, found := prices[market]; found && !previous.Equal(quote.amount) {
				// A shared market price cannot be chosen from conflicting quotes.
				prices[market] = decimal.Zero
			} else {
				prices[market] = quote.amount
			}
		}
	}
	for key, price := range prices {
		if price.IsZero() {
			continue
		}
		quoteAsset, err := assets.EnsureBySymbolKind(ctx, key.currency, model.AssetKindFiat, key.currency)
		if err != nil {
			return result, fmt.Errorf("plaid: ensure quote asset %s: %w", key.currency, err)
		}
		if err := priceRepo.Insert(ctx, &model.Price{
			AssetID:      key.assetID,
			QuoteAssetID: quoteAsset.ID,
			AsOf:         key.asOf,
			Price:        price,
			Source:       "plaid",
		}); err != nil {
			return result, fmt.Errorf("insert price: %w", err)
		}
		result.PricesObserved++
	}
	result.complete = complete
	result.assetBySecurity = assetBySecurity
	if assetConflict {
		return result, errInvestmentAssetConflict
	}
	if h.recordStatus {
		if len(skipped) != 0 {
			verified := make(map[observedPositionKey]time.Time, len(previous))
			for _, prior := range previous {
				verified[observedPositionKey{prior.AccountID, prior.AssetID}] = prior.AsOf
			}
			notices := make([]string, 0, len(skipped))
			for _, entry := range skipped {
				notices = append(notices, service.HoldingNoticeLine(entry.key.accountID, entry.symbol, entry.reason, verified[entry.key]))
			}
			slices.Sort(notices)
			message := strings.Join(slices.Compact(notices), "\n")
			return result, repository.NewPlaidItemRepository(tx).UpdateSyncStatus(ctx, userID, item.ID, "ok_with_errors", &message)
		}
		return result, repository.NewPlaidItemRepository(tx).MarkHoldingsSynced(ctx, userID, item.ID, h.asOf)
	}
	return result, nil
}

// Only a single unambiguous report can establish an opening. Keep
// provider order for asset resolution, and all rows for the current view.
func uniqueReportedHoldings(rows []PlaidHolding) []PlaidHolding {
	seen := map[investmentSecurityKey]bool{}
	unique := make([]PlaidHolding, 0, len(rows))
	for _, row := range rows {
		k := investmentSecurityKey{row.PlaidAccountID, row.PlaidSecurityID}
		if !seen[k] {
			seen[k] = true
			unique = append(unique, row)
		}
	}
	return unique
}

// priceTime dates a price by the day Plaid gives for it: a bank can repeat
// Friday's price all weekend. It stays just before that day's market close,
// which outranks it.
func priceTime(date string, asOf time.Time) time.Time {
	d, err := time.Parse(time.DateOnly, date)
	if end := d.Add(24*time.Hour - time.Minute); err == nil && end.Before(asOf) {
		return end
	}
	return asOf
}

// A missing holding can establish zero only when the reported holdings
// account for the portfolio total in the same currency.
func completePortfolios(snapshot HoldingsResult, assets map[investmentSecurityKey]int64, asOf time.Time) map[string]completePortfolio {
	complete := make(map[string]completePortfolio)
	values := make(map[string]decimal.Decimal)
	for id, balance := range snapshot.PortfolioBalances {
		if balance.currency != "" && balance.Current.Valid && (!balance.Current.Decimal.IsZero() || balance.confirmedEmpty()) {
			complete[id] = completePortfolio{
				asOf: asOf, currency: balance.currency, held: make(map[int64]bool), hasCashOrMargin: balance.hasCashOrMargin,
			}
		}
	}
	for _, holding := range snapshot.Holdings {
		id := holding.PlaidAccountID
		portfolio, ok := complete[id]
		if !ok {
			continue
		}
		asset := assets[investmentSecurityKey{id, holding.PlaidSecurityID}]
		if asset == 0 || holding.MissingQuantity || holding.MissingValue || holding.IsoCurrencyCode != portfolio.currency ||
			holding.Quantity.IsZero() != holding.InstitutionValue.IsZero() {
			delete(complete, id)
			continue
		}
		portfolio.held[asset] = true
		values[id] = values[id].Add(holding.InstitutionValue)
	}
	for id := range complete {
		if !snapshot.PortfolioBalances[id].matchesHoldings(values[id]) {
			delete(complete, id)
		}
	}
	return complete
}

// Round the sum once. Never round away a difference in a more precise
// report or infer an empty portfolio from a small nonzero balance.
func (b ReportedBalances) matchesHoldings(sum decimal.Decimal) bool {
	total := b.Current.Decimal
	if sum.Equal(total) {
		return true
	}
	unit, err := currency.ParseISO(b.currency)
	if total.IsZero() || err != nil || unit == currency.XXX || unit == currency.XTS {
		return false
	}
	scale, _ := currency.Accounting.Rounding(unit)
	return sum.Round(int32(scale)).Equal(total)
}
