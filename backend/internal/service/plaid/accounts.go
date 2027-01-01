package plaid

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
)

// SyncAccountsResult is what one account discovery found, and what the rest
// of the sync needs to know about it.
type SyncAccountsResult struct {
	Created                   int
	Updated                   int
	Products                  []LinkProduct
	portfoliosNeedingHoldings []string
	creditAccountIDs          []string
	productAccess             ItemProducts
	hasBankAccounts           bool
	itemID                    int64
	investmentItem            *model.PlaidItem
	investmentAccountIDs      []string
	// reportedCash holds the fresh balances until the entries are imported.
	reportedCash map[string]decimal.Decimal
}

func (a SyncAccountsResult) syncsBankTransactions() bool {
	return a.hasBankAccounts && (a.productAccess.granted(LinkTransactions) || a.productAccess.unknown())
}

// Consent alone must not start a holdings pull for a bank-only selection.
// Initialized items still need the holdings check if a local portfolio
// disappeared while Plaid continues reporting it.
func (a SyncAccountsResult) syncsHoldings() bool {
	return a.productAccess.granted(LinkInvestments) &&
		(len(a.portfoliosNeedingHoldings) > 0 || slices.Contains(a.productAccess.Products, LinkInvestments))
}

// discoverAccounts reads a connection's accounts, works out which of the
// owner's accounts each one is, and creates the new ones.
func (s *Service) discoverAccounts(ctx context.Context, userID int64, plaidItemID string) (out SyncAccountsResult, retErr error) {
	if !s.Configured() || s.acctRepo == nil || s.db == nil {
		return out, ErrNotConfigured
	}
	item, err := findItem(ctx, s.itemRepo, userID, plaidItemID)
	if err != nil {
		return out, err
	}
	defer func() {
		if retErr != nil {
			s.recordSyncFailure(context.WithoutCancel(ctx), item, retErr)
		}
	}()
	token, err := s.accessToken(item)
	if err != nil {
		return out, err
	}
	result, err := s.client.FetchAccounts(ctx, token)
	if err != nil {
		return out, err
	}

	// Authorizing again moves the date, and the sync after it brings the new one.
	if err := s.itemRepo.SetConsentExpiry(ctx, userID, item.ID, result.ConsentExpiresAt); err != nil {
		return out, fmt.Errorf("plaid: save consent expiry: %w", err)
	}

	var institution string
	switch {
	case result.InstitutionID != nil && *result.InstitutionID != "":
		institution = *result.InstitutionID
	case item.InstitutionID != nil:
		institution = *item.InstitutionID
	}
	out.itemID, out.productAccess = item.ID, result.ItemProducts
	out.Products = make([]LinkProduct, 0, 2)
	for _, product := range result.Products {
		if product == LinkTransactions || product == LinkInvestments {
			out.Products = append(out.Products, product)
		}
	}
	// A discovery that selected no portfolios differs from a holdings-only
	// pull with no discovery. Only the latter covers every linked portfolio.
	out.portfoliosNeedingHoldings = []string{}

	bindings, err := s.bindAccounts(ctx, item, institution, result.Accounts)
	if err != nil {
		return out, err
	}
	investmentsGranted := result.granted(LinkInvestments)
	out.reportedCash = make(map[string]decimal.Decimal)
	var hasInvestmentAccounts bool
	for _, binding := range bindings {
		reported, account := binding.reported, binding.account
		if binding.created {
			out.Created++
		} else {
			out.Updated++
		}
		out.hasBankAccounts = out.hasBankAccounts || model.IsBankAccountType(account.AccountType)
		if account.AccountType == "credit_card" {
			out.creditAccountIDs = append(out.creditAccountIDs, reported.PlaidAccountID)
		}
		if model.IsPortfolioAccountType(account.AccountType) {
			out.portfoliosNeedingHoldings = append(out.portfoliosNeedingHoldings, reported.PlaidAccountID)
			if reported.Type == "investment" || reported.Type == "brokerage" {
				hasInvestmentAccounts = true
				if investmentsGranted {
					out.investmentAccountIDs = append(out.investmentAccountIDs, reported.PlaidAccountID)
				}
			}
		} else if reported.Balances.Current.Valid {
			out.reportedCash[reported.PlaidAccountID] = cashQuantity(account.AccountType, reported.Balances.Current.Decimal)
		}
		if err := s.writeHolderNames(ctx, account.ID, reported.HolderNames); err != nil {
			return out, err
		}
	}
	// With entries to import, the balances are compared after them.
	if !out.syncsBankTransactions() {
		for _, binding := range bindings {
			if quantity, ok := out.reportedCash[binding.reported.PlaidAccountID]; ok {
				if err := s.recordReportedCash(ctx, binding.account, quantity); err != nil {
					return out, err
				}
			}
		}
	}
	// Plaid can accept the renewed credentials before reflecting the new
	// grants. With no product to run, account discovery clears the old login
	// error so the scheduler can check for the grants on its next pass.
	if item.LastSyncStatus == "reauth_required" && !out.syncsBankTransactions() && !out.syncsHoldings() {
		if err := s.itemRepo.ClearReauthorization(ctx, item); err != nil {
			return out, fmt.Errorf("plaid: clear renewed login status: %w", err)
		}
	}
	if hasInvestmentAccounts && !result.unknown() && item.InvestmentTransactionsEnabled != investmentsGranted {
		if err := s.itemRepo.SetInvestmentTransactionsEnabled(ctx, userID, item.ID, investmentsGranted); err != nil {
			return out, fmt.Errorf("plaid: update investment sync status: %w", err)
		}
		item.InvestmentTransactionsEnabled = investmentsGranted
	}
	if len(out.investmentAccountIDs) > 0 {
		out.investmentItem = item
	}
	s.fillInstitution(ctx, item, result)
	return out, nil
}

func (s *Service) recordReportedCash(ctx context.Context, account model.Account, quantity decimal.Decimal) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return reconcileCash(ctx, tx, account, &quantity, false)
	})
}

func (s *Service) fillInstitution(ctx context.Context, item *model.PlaidItem, accounts AccountsResult) {
	if item.InstitutionID != nil && item.InstitutionName != nil {
		return
	}
	id, name := item.InstitutionID, item.InstitutionName
	if id == nil {
		id = accounts.InstitutionID
	}
	if name == nil {
		name = accounts.InstitutionName
		if name == nil && id != nil {
			lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			found, err := s.client.FetchInstitutionName(lookupCtx, *id)
			cancel()
			if err == nil {
				name = strPtr(strings.TrimSpace(found))
			}
		}
	}
	// Metadata is best effort. Leave missing fields for the next sync to retry.
	if (item.InstitutionID == nil && id != nil) || (item.InstitutionName == nil && name != nil) {
		_ = s.itemRepo.FillInstitution(ctx, item.UserID, item.ID, id, name)
	}
}

// cashQuantity turns a reported balance into the ledger's sign. Plaid reports
// card and loan balances as a positive amount owed; here a debt is negative
// (ADR-0013).
func cashQuantity(accountType string, reported decimal.Decimal) decimal.Decimal {
	if model.IsLiabilityAccountType(accountType) {
		return reported.Neg()
	}
	return reported
}

// writeHolderNames keeps every owner of a joint account in one value.
func (s *Service) writeHolderNames(ctx context.Context, accountID int64, names []string) error {
	cleaned := make([]string, 0, len(names))
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			cleaned = append(cleaned, n)
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	holders := strings.Join(cleaned, "; ")
	err := repository.SaveAccountIdentity(ctx, s.db, accountID, model.AccountIdentityChanges{HolderName: &holders})
	if err != nil {
		return fmt.Errorf("plaid: save holder name: %w", err)
	}
	return nil
}

// accountLink records that a connection's account is, or was, one of the
// owner's accounts, or that the owner still has to say which one it is. The
// connection an account takes its data from now is on the account itself.
type accountLink struct {
	ID           int64
	UserID       int64
	PlaidItemID  int64
	ExternalID   string
	AccountID    *int64
	Institution  string
	Name         string
	Mask         *string
	AccountType  string
	Currency     string
	ConfirmedNew bool
	// RelinkedAt is when this connection took over an account that already
	// had entries from another one.
	RelinkedAt *time.Time
	// The connection the account follows now, read by loadItemAccounts.
	HolderItem    *string `gorm:"->"`
	HolderAccount *string `gorm:"->"`
}

func (accountLink) TableName() string { return "plaid_account_links" }

func (l accountLink) unresolved() bool { return l.AccountID == nil && !l.ConfirmedNew }

type accountBinding struct {
	reported DiscoveredAccount
	account  model.Account
	created  bool
}

// quotedAccount carries the currency an account is kept in.
type quotedAccount struct {
	model.Account
	Quote string
}

// bindAccounts decides which of the owner's accounts each reported account
// is. A newer connection takes an account over from an older one; the older
// one stands by until the newer one is disconnected. An account Offbook
// cannot place waits for the owner without holding up the others.
func (s *Service) bindAccounts(ctx context.Context, item *model.PlaidItem, institution string, incoming []DiscoveredAccount) ([]accountBinding, error) {
	var bindings []accountBinding
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(ctx, tx, item.UserID); err != nil {
			return err
		}
		if _, err := repository.NewPlaidItemRepository(tx).GetByID(ctx, item.UserID, item.ID); err != nil {
			return err
		}
		b, err := loadBinder(ctx, tx, item, institution, incoming)
		if err != nil {
			return err
		}
		for _, row := range b.ordered(incoming) {
			binding, err := b.bind(row)
			if err != nil {
				return err
			}
			if binding != nil {
				bindings = append(bindings, *binding)
			}
		}
		return nil
	})
	return bindings, err
}

type accountBinder struct {
	ctx         context.Context
	tx          *gorm.DB
	item        *model.PlaidItem
	institution string
	accounts    []quotedAccount
	links       map[string]accountLink     // this connection's, by its account ID
	others      map[string]model.PlaidItem // every connection of the owner, disconnected ones too
	names       map[int64][]string         // what other connections call each account
	present     map[string]bool            // account IDs in this discovery
	claimed     map[int64]bool             // accounts already placed in this discovery
}

func loadBinder(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, institution string, incoming []DiscoveredAccount) (*accountBinder, error) {
	b := &accountBinder{
		ctx: ctx, tx: tx, item: item, institution: institution,
		links: map[string]accountLink{}, others: map[string]model.PlaidItem{},
		names: map[int64][]string{}, present: map[string]bool{}, claimed: map[int64]bool{},
	}
	for _, row := range incoming {
		if row.PlaidAccountID == "" || b.present[row.PlaidAccountID] {
			return nil, errors.New("plaid: invalid account identifiers in discovery")
		}
		b.present[row.PlaidAccountID] = true
	}
	var links []accountLink
	if err := tx.Where("user_id = ?", item.UserID).Find(&links).Error; err != nil {
		return nil, err
	}
	for _, link := range links {
		if link.PlaidItemID == item.ID {
			b.links[link.ExternalID] = link
		} else if link.AccountID != nil && link.Name != "" {
			b.names[*link.AccountID] = append(b.names[*link.AccountID], link.Name)
		}
	}
	var items []model.PlaidItem
	if err := tx.Unscoped().Where("user_id = ?", item.UserID).Find(&items).Error; err != nil {
		return nil, err
	}
	for _, other := range items {
		b.others[other.PlaidItemID] = other
	}
	return b, linkedAccounts(tx, item.UserID).Order("accounts.id").Scan(&b.accounts).Error
}

// linkedAccounts selects accounts that take their data from a connection, or
// did before it was disconnected or they were deleted.
func linkedAccounts(tx *gorm.DB, userID int64) *gorm.DB {
	return tx.Unscoped().Model(&model.Account{}).Select("accounts.*, assets.symbol AS quote").
		Joins("JOIN assets ON assets.id = accounts.primary_quote_asset_id").
		Where("accounts.user_id = ? AND (accounts.plaid_item_id IS NOT NULL OR accounts.plaid_account_id IS NOT NULL)", userID)
}

// ordered puts the accounts Offbook already recognizes first, so that a guess
// never takes one of them.
func (b *accountBinder) ordered(incoming []DiscoveredAccount) []DiscoveredAccount {
	rows := slices.Clone(incoming)
	slices.SortStableFunc(rows, func(x, y DiscoveredAccount) int {
		known := func(row DiscoveredAccount) int {
			if b.recognize(row, b.links[row.PlaidAccountID]) != nil {
				return 0
			}
			return 1
		}
		return known(x) - known(y)
	})
	return rows
}

func (b *accountBinder) bind(row DiscoveredAccount) (*accountBinding, error) {
	link, seen := b.links[row.PlaidAccountID]
	if !seen {
		link = accountLink{
			UserID: b.item.UserID, PlaidItemID: b.item.ID, ExternalID: row.PlaidAccountID,
			Institution: b.institution, Name: row.Name, Mask: row.Mask,
			AccountType: MapAccountType(row.Type, row.Subtype), Currency: row.Currency,
		}
	}
	match := b.recognize(row, link)
	if match == nil && link.AccountID != nil {
		return nil, nil // the account it was is gone for good
	}
	if match == nil && !link.ConfirmedNew {
		var unsure bool
		if match, unsure = b.guess(row, link); unsure {
			return nil, b.ask(link)
		}
	}
	if match == nil {
		return b.create(row, link)
	}
	if match.DeletedAt.Valid {
		link.AccountID = &match.ID
		return nil, b.saveLink(link)
	}
	here := match.PlaidItemID != nil && *match.PlaidItemID == b.item.PlaidItemID
	if b.claimed[match.ID] || (here && match.PlaidAccountID != nil && *match.PlaidAccountID != row.PlaidAccountID && b.present[*match.PlaidAccountID]) {
		// Two reported accounts cannot both be this one.
		return nil, b.ask(link)
	}
	b.claimed[match.ID] = true
	return b.follow(row, link, match.Account, here)
}

// recognize finds the account this row already is: by the owner's answer, by
// the ID it has now, or by the lasting ID some banks give an account.
func (b *accountBinder) recognize(row DiscoveredAccount, link accountLink) *quotedAccount {
	var lasting []*quotedAccount
	for i := range b.accounts {
		a := &b.accounts[i]
		switch {
		case link.AccountID != nil:
			if a.ID == *link.AccountID {
				return a
			}
		case a.PlaidAccountID != nil && *a.PlaidAccountID == row.PlaidAccountID:
			return a
		case !a.DeletedAt.Valid && row.PersistentID != "" && a.PlaidPersistentID != nil && *a.PlaidPersistentID == row.PersistentID &&
			b.institution != "" && a.InstitutionSlug == b.institution:
			lasting = append(lasting, a)
		}
	}
	if link.ConfirmedNew || len(lasting) != 1 {
		return nil
	}
	return lasting[0]
}

// guess looks for the one account that fits. The same last digits, type and
// name at the same bank settle it. Otherwise only the owner can tell.
func (b *accountBinder) guess(row DiscoveredAccount, link accountLink) (*quotedAccount, bool) {
	var same, possible []*quotedAccount
	for i := range b.accounts {
		a := &b.accounts[i]
		if b.claimed[a.ID] || !link.couldBe(*a) || (a.PlaidAccountID != nil && b.present[*a.PlaidAccountID]) {
			continue
		}
		if a.PlaidPersistentID != nil && row.PersistentID != "" && *a.PlaidPersistentID != row.PersistentID && a.InstitutionSlug == b.institution {
			continue
		}
		if link.Mask != nil && a.LastFour != nil && link.AccountType == a.AccountType && b.goesBy(a, link.Name) {
			same = append(same, a)
		} else {
			possible = append(possible, a)
		}
	}
	switch {
	case len(same) == 1:
		return same[0], false
	case len(same) == 0 && len(possible) == 0:
		return nil, false
	default:
		return nil, true
	}
}

// goesBy reports whether the bank used this name for the account before.
// Where Offbook has no record of that, the name on the account has to do.
func (b *accountBinder) goesBy(a *quotedAccount, name string) bool {
	names := b.names[a.ID]
	if len(names) == 0 {
		names = []string{a.Name}
	}
	return slices.ContainsFunc(names, func(known string) bool {
		return strings.EqualFold(strings.TrimSpace(known), strings.TrimSpace(name))
	})
}

// couldBe rules out accounts at another bank, of another kind or currency, or
// with other last digits.
func (l accountLink) couldBe(a quotedAccount) bool {
	return !a.DeletedAt.Valid && a.PlaidItemID != nil &&
		(l.Institution == "" || a.InstitutionSlug == "" || a.InstitutionSlug == l.Institution) &&
		accountClass(l.AccountType) == accountClass(a.AccountType) &&
		(l.Currency == "" || l.Currency == a.Quote) &&
		(l.Mask == nil || a.LastFour == nil || *l.Mask == *a.LastFour)
}

// accountClass is coarse on purpose: banks move an account between checking,
// savings and cash management without it becoming another account.
func accountClass(accountType string) string {
	switch {
	case model.IsPortfolioAccountType(accountType):
		return "portfolio"
	case model.IsLiabilityAccountType(accountType):
		return "debt"
	default:
		return "cash"
	}
}

func (b *accountBinder) ask(link accountLink) error {
	link.AccountID, link.ConfirmedNew = nil, false
	return b.saveLink(link)
}

func (b *accountBinder) create(row DiscoveredAccount, link accountLink) (*accountBinding, error) {
	quote, err := repository.NewAssetRepository(b.tx).EnsureBySymbolKind(b.ctx, row.Currency, model.AssetKindFiat, row.Currency)
	if err != nil {
		return nil, fmt.Errorf("plaid: resolve account currency: %w", err)
	}
	account := model.Account{
		UserID: b.item.UserID, Name: row.Name, InstitutionSlug: b.institution,
		AccountType: link.AccountType, PrimaryQuoteAssetID: quote.ID, LastFour: row.Mask, IsActive: true,
		TaxTreatment: TaxTreatmentForAccount(row.Type, row.Subtype),
		Unsecured:    model.UnsecuredLoan(link.AccountType, row.Name, b.institution, row.Subtype),
		PlaidItemID:  &b.item.PlaidItemID, PlaidAccountID: &row.PlaidAccountID, PlaidPersistentID: strPtr(row.PersistentID),
	}
	if err := repository.NewAccountRepository(b.tx).Create(b.ctx, &account); err != nil {
		return nil, err
	}
	link.AccountID = &account.ID
	return &accountBinding{reported: row, account: account, created: true}, b.saveLink(link)
}

// follow makes this connection the one the account takes its data from,
// unless a newer live connection already is.
func (b *accountBinder) follow(row DiscoveredAccount, link accountLink, account model.Account, here bool) (*accountBinding, error) {
	link.AccountID = &account.ID
	sameID := account.PlaidAccountID != nil && *account.PlaidAccountID == row.PlaidAccountID
	switch {
	case account.PlaidItemID == nil || (here && sameID):
	case here:
		// The bank renamed the account. Its sync position and entry IDs still
		// hold, so an earlier takeover keeps its date. Investment history has
		// no position: match it again.
		if account.PlaidAccountID != nil {
			link.RelinkedAt = b.links[*account.PlaidAccountID].RelinkedAt
		}
		if model.IsPortfolioAccountType(account.AccountType) {
			link.RelinkedAt = new(time.Now().UTC())
		}
		if err := b.rememberHolder(account); err != nil {
			return nil, err
		}
	default:
		if holder := b.others[*account.PlaidItemID]; !holder.DeletedAt.Valid && holder.ID > b.item.ID {
			return nil, b.saveLink(link)
		}
		if err := b.rememberHolder(account); err != nil {
			return nil, err
		}
		link.RelinkedAt = new(time.Now().UTC())
		// Read the whole history again: this connection's own position does
		// not cover what it was not importing.
		if err := b.tx.Model(b.item).UpdateColumn("cursor", nil).Error; err != nil {
			return nil, err
		}
	}
	if err := b.saveLink(link); err != nil {
		return nil, err
	}
	account.PlaidItemID, account.PlaidAccountID = &b.item.PlaidItemID, &row.PlaidAccountID
	if account.PlaidPersistentID == nil {
		account.PlaidPersistentID = strPtr(row.PersistentID)
	}
	updates := map[string]any{
		"plaid_item_id": account.PlaidItemID, "plaid_account_id": account.PlaidAccountID, "plaid_persistent_id": account.PlaidPersistentID,
	}
	// Auto-select the treatment only until the owner has chosen one.
	if account.TaxTreatment == nil {
		if tax := TaxTreatmentForAccount(row.Type, row.Subtype); tax != nil {
			updates["tax_treatment"] = *tax
			account.TaxTreatment = tax
		}
	}
	err := b.tx.Model(&model.Account{}).Where("user_id = ? AND id = ?", account.UserID, account.ID).Updates(updates).Error
	return &accountBinding{reported: row, account: account}, err
}

// rememberHolder notes which account the connection that is losing it had,
// so that it can take the account back.
func (b *accountBinder) rememberHolder(account model.Account) error {
	holder := b.others[*account.PlaidItemID]
	if holder.ID == 0 || account.PlaidAccountID == nil {
		return nil
	}
	return b.tx.Exec(`INSERT INTO plaid_account_links (user_id, plaid_item_id, external_id, account_id, institution, name, mask, account_type, currency)
		SELECT a.user_id, ?, a.plaid_account_id, a.id, a.institution_slug, a.name, a.last_four, a.account_type, q.symbol
		FROM accounts a JOIN assets q ON q.id = a.primary_quote_asset_id WHERE a.id = ?
		ON CONFLICT (plaid_item_id, external_id) DO UPDATE SET account_id = EXCLUDED.account_id`, holder.ID, account.ID).Error
}

func (b *accountBinder) saveLink(link accountLink) error {
	if err := b.tx.Save(&link).Error; err != nil {
		return err
	}
	b.links[link.ExternalID] = link
	return nil
}

// itemAccounts says what a connection may import, by its account ID.
type itemAccounts struct {
	item  *model.PlaidItem
	links map[string]accountLink
}

func loadItemAccounts(tx *gorm.DB, item *model.PlaidItem) (itemAccounts, error) {
	var rows []accountLink
	err := tx.Raw(`SELECT l.*, a.plaid_item_id AS holder_item, a.plaid_account_id AS holder_account
		FROM plaid_account_links l LEFT JOIN accounts a ON a.id = l.account_id AND a.deleted_at IS NULL
		WHERE l.user_id = ? AND l.plaid_item_id = ?`, item.UserID, item.ID).Scan(&rows).Error
	out := itemAccounts{item: item, links: make(map[string]accountLink, len(rows))}
	for _, row := range rows {
		out.links[row.ExternalID] = row
	}
	return out, err
}

// standsBy reports an account that follows another connection now, follows
// this one under another ID, or was deleted.
func (a itemAccounts) standsBy(id string) bool {
	link, ok := a.links[id]
	return ok && link.AccountID != nil &&
		(link.HolderItem == nil || *link.HolderItem != a.item.PlaidItemID || link.HolderAccount == nil || *link.HolderAccount != id)
}

// open reports whether this connection imports an account's records.
func (a itemAccounts) open(id string) bool {
	return !a.standsBy(id) && !a.waits(id)
}

// waits reports an account the owner still has to place.
func (a itemAccounts) waits(id string) bool {
	link, ok := a.links[id]
	return ok && link.unresolved()
}

// takeover is the link of an account this connection took over, if it did.
func (a itemAccounts) takeover(id string) *accountLink {
	if link, ok := a.links[id]; ok && a.open(id) && link.RelinkedAt != nil && link.AccountID != nil {
		return &link
	}
	return nil
}
